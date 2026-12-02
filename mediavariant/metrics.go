package mediavariant

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Metrics are the Prometheus collectors of the handler. Register them in the
// kernel registry: mediavariant.NewMetrics(reg.Prometheus) where reg is a
// *metrics.Registry. All methods are safe on a nil *Metrics.
type Metrics struct {
	requests *prometheus.CounterVec   // result: hit|miss|orig|fallback|bad_request
	fallback *prometheus.CounterVec   // reason of each fallback
	convert  *prometheus.HistogramVec // conversion seconds by outcome
	cacheB   prometheus.GaugeFunc
}

// NewMetrics creates and registers the collectors (reg may be nil: unregistered).
// cache, when not nil, exports its byte size as a gauge.
func NewMetrics(reg prometheus.Registerer, cache *DiskLRU) *Metrics {
	m := &Metrics{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "mediavariant_requests_total",
			Help: "Image variant requests by result (hit|miss|orig|fallback|bad_request).",
		}, []string{"result"}),
		fallback: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "mediavariant_fallback_total",
			Help: "Variant requests answered with the original, by reason.",
		}, []string{"reason"}),
		convert: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "mediavariant_convert_seconds",
			Help:    "Time spent converting one image, by outcome (ok|orig|error).",
			Buckets: []float64{.05, .1, .25, .5, 1, 2, 5, 10, 30},
		}, []string{"outcome"}),
	}
	if cache != nil {
		m.cacheB = prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "mediavariant_cache_bytes",
			Help: "Bytes stored in the variant disk cache.",
		}, func() float64 { return float64(cache.Bytes()) })
	}
	if reg != nil {
		reg.MustRegister(m.requests, m.fallback, m.convert)
		if m.cacheB != nil {
			reg.MustRegister(m.cacheB)
		}
	}
	return m
}

func (m *Metrics) result(r string) {
	if m != nil {
		m.requests.WithLabelValues(r).Inc()
	}
}

func (m *Metrics) fellBack(reason string) {
	if m != nil {
		m.requests.WithLabelValues("fallback").Inc()
		m.fallback.WithLabelValues(reason).Inc()
	}
}

func (m *Metrics) converted(outcome string, d time.Duration) {
	if m != nil {
		m.convert.WithLabelValues(outcome).Observe(d.Seconds())
	}
}
