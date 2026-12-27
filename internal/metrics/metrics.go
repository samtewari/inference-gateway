package metrics

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/samtewari/inference-gateway/internal/health"
)

type Metrics struct {
	registry             *prometheus.Registry
	QueueDepth           prometheus.Gauge
	InFlight             prometheus.Gauge
	QueueWait            prometheus.Histogram
	TTFT                 prometheus.Histogram
	InterToken           prometheus.Histogram
	RequestDuration      prometheus.Histogram
	TokensPerSecond      prometheus.Histogram
	UpstreamErrors       *prometheus.CounterVec
	CircuitState         *prometheus.GaugeVec
	RetriesTotal         prometheus.Counter
	RetryBudgetExhausted prometheus.Counter
}

func New(registry *prometheus.Registry) *Metrics {
	if registry == nil {
		registry = prometheus.NewRegistry()
	}
	m := &Metrics{
		registry: registry,
		QueueDepth: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "inference_gateway_queue_depth",
			Help: "Current number of requests waiting in the admission queue.",
		}),
		InFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "inference_gateway_in_flight",
			Help: "Current number of in-flight proxied requests.",
		}),
		QueueWait: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "inference_gateway_queue_wait_seconds",
			Help:    "Time requests spend waiting in the admission queue.",
			Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
		}),
		TTFT: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "inference_gateway_ttft_seconds",
			Help:    "Time from dispatch to first streamed token.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
		}),
		InterToken: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "inference_gateway_inter_token_seconds",
			Help:    "Delay between consecutive streamed tokens.",
			Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1},
		}),
		RequestDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "inference_gateway_request_duration_seconds",
			Help:    "End-to-end request latency.",
			Buckets: []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60},
		}),
		TokensPerSecond: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "inference_gateway_tokens_per_second",
			Help:    "Mean streamed tokens per second per completed request.",
			Buckets: []float64{1, 5, 10, 20, 40, 80, 120, 200, 400, 800},
		}),
		UpstreamErrors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "inference_gateway_upstream_errors_total",
			Help: "Total upstream errors by class.",
		}, []string{"class"}),
		CircuitState: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "inference_gateway_circuit_state",
			Help: "Circuit breaker state per backend (0=closed, 1=half_open, 2=open).",
		}, []string{"backend"}),
		RetriesTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "inference_gateway_retries_total",
			Help: "Total number of upstream retry attempts.",
		}),
		RetryBudgetExhausted: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "inference_gateway_retry_budget_exhausted_total",
			Help: "Total number of retries skipped due to exhausted retry budget.",
		}),
	}
	registry.MustRegister(
		m.QueueDepth,
		m.InFlight,
		m.QueueWait,
		m.TTFT,
		m.InterToken,
		m.RequestDuration,
		m.TokensPerSecond,
		m.UpstreamErrors,
		m.CircuitState,
		m.RetriesTotal,
		m.RetryBudgetExhausted,
	)
	return m
}

func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

func (m *Metrics) Registry() *prometheus.Registry {
	return m.registry
}

func (m *Metrics) ObserveQueueWait(d time.Duration) {
	m.QueueWait.Observe(d.Seconds())
}

func (m *Metrics) ObserveTTFT(d time.Duration) {
	m.TTFT.Observe(d.Seconds())
}

func (m *Metrics) ObserveInterToken(d time.Duration) {
	m.InterToken.Observe(d.Seconds())
}

func (m *Metrics) ObserveRequestDuration(d time.Duration) {
	m.RequestDuration.Observe(d.Seconds())
}

func (m *Metrics) ObserveTokensPerSecond(tps float64) {
	if tps >= 0 {
		m.TokensPerSecond.Observe(tps)
	}
}

func (m *Metrics) IncUpstreamError(class string) {
	m.UpstreamErrors.WithLabelValues(class).Inc()
}

func (m *Metrics) IncRetry() {
	m.RetriesTotal.Inc()
}

func (m *Metrics) IncRetryBudgetExhausted() {
	m.RetryBudgetExhausted.Inc()
}

func (m *Metrics) SetCircuitState(backend string, state health.State) {
	var v float64
	switch state {
	case health.StateClosed:
		v = 0
	case health.StateHalfOpen:
		v = 1
	case health.StateOpen:
		v = 2
	}
	m.CircuitState.WithLabelValues(backend).Set(v)
}
