package router

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Resolver interface {
	LookupHost(ctx context.Context, host string) ([]string, error)
}

type NetResolver struct {
	Resolver *net.Resolver
}

func (r NetResolver) LookupHost(ctx context.Context, host string) ([]string, error) {
	res := r.Resolver
	if res == nil {
		res = net.DefaultResolver
	}
	return res.LookupHost(ctx, host)
}

type DNSConfig struct {
	Service         string
	Port            int
	Scheme          string
	HealthPath      string
	RefreshInterval time.Duration
	Resolver        Resolver
	OnReconcile     func([]*Backend)
}

type DNSDiscovery struct {
	cfg  DNSConfig
	pool *Pool
	wg   sync.WaitGroup
}

func NewDNSDiscovery(pool *Pool, cfg DNSConfig) (*DNSDiscovery, error) {
	if pool == nil {
		return nil, errors.New("pool must not be nil")
	}
	if strings.TrimSpace(cfg.Service) == "" {
		return nil, errors.New("dns service must not be empty")
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return nil, errors.New("dns port must be in [1, 65535]")
	}
	if cfg.Scheme == "" {
		cfg.Scheme = "http"
	}
	if cfg.HealthPath == "" {
		cfg.HealthPath = "/health"
	}
	if cfg.RefreshInterval <= 0 {
		cfg.RefreshInterval = 2 * time.Second
	}
	if cfg.Resolver == nil {
		cfg.Resolver = NetResolver{}
	}
	return &DNSDiscovery{
		cfg:  cfg,
		pool: pool,
	}, nil
}

func (d *DNSDiscovery) RefreshOnce(ctx context.Context) error {
	addrs, err := d.cfg.Resolver.LookupHost(ctx, d.cfg.Service)
	if err != nil {
		return fmt.Errorf("lookup %q: %w", d.cfg.Service, err)
	}
	seen := make(map[string]struct{}, len(addrs))
	cleaned := make([]string, 0, len(addrs))
	for _, raw := range addrs {
		addr := strings.TrimSpace(raw)
		if addr == "" {
			continue
		}
		if ip := net.ParseIP(addr); ip == nil || ip.To4() == nil {
			continue
		}
		if _, dup := seen[addr]; dup {
			continue
		}
		seen[addr] = struct{}{}
		cleaned = append(cleaned, addr)
	}
	if len(cleaned) == 0 {
		return errors.New("dns lookup returned no IPv4 addresses")
	}
	sort.Strings(cleaned)
	cfgs := make([]BackendConfig, 0, len(cleaned))
	for _, ip := range cleaned {
		hostPort := net.JoinHostPort(ip, strconv.Itoa(d.cfg.Port))
		cfgs = append(cfgs, BackendConfig{
			Name:       hostPort,
			URL:        d.cfg.Scheme + "://" + hostPort,
			HealthPath: d.cfg.HealthPath,
		})
	}
	if err := d.pool.Reconcile(cfgs); err != nil {
		return err
	}
	if d.cfg.OnReconcile != nil {
		d.cfg.OnReconcile(d.pool.Backends())
	}
	return nil
}

func (d *DNSDiscovery) Start(ctx context.Context) {
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		ticker := time.NewTicker(d.cfg.RefreshInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = d.RefreshOnce(ctx)
			}
		}
	}()
}

func (d *DNSDiscovery) Wait() {
	d.wg.Wait()
}
