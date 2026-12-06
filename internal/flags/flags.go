package flags

import (
	"context"
	"errors"

	flagd "github.com/open-feature/go-sdk-contrib/providers/flagd/pkg"
	"github.com/open-feature/go-sdk/openfeature"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/user/shopping-cart-basket/internal/config"
	"go.uber.org/zap"
)

const cartSummaryKey = "basket-cart-summary"

type BooleanDetailer interface {
	BooleanValueDetails(ctx context.Context, flag string, defaultValue bool, evalCtx openfeature.EvaluationContext, options ...openfeature.Option) (openfeature.BooleanEvaluationDetails, error)
}

type Flags struct {
	detailer   BooleanDetailer
	counter    *prometheus.CounterVec
	logger     *zap.Logger
	registered bool
}

func New(cfg *config.Config, reg prometheus.Registerer, logger *zap.Logger) (*Flags, error) {
	f, err := newFlags(reg, logger)
	if err != nil {
		return nil, err
	}
	if cfg == nil {
		return f, errors.New("nil feature flag config")
	}
	if cfg.FlagdHost == "" {
		return f, nil
	}
	port := cfg.FlagdPort
	if port < 1 || port > 65535 {
		port = 8013
	}
	p, err := flagd.NewProvider(flagd.WithHost(cfg.FlagdHost), flagd.WithPort(uint16(port)))
	if err != nil {
		f.logger.Warn("failed to configure flagd provider", zap.Error(err))
		return f, nil
	}
	if err := openfeature.SetProvider(p); err != nil {
		f.logger.Warn("failed to register flagd provider", zap.Error(err))
		return f, nil
	}
	f.detailer = openfeature.NewDefaultClient()
	f.registered = true
	return f, nil
}

func NewWithDetailer(d BooleanDetailer, reg prometheus.Registerer, logger *zap.Logger) (*Flags, error) {
	f, err := newFlags(reg, logger)
	if err != nil {
		return nil, err
	}
	f.detailer = d
	return f, nil
}

func newFlags(reg prometheus.Registerer, logger *zap.Logger) (*Flags, error) {
	c := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "basket_flag_evaluations_total", Help: "Feature flag evaluations by flag, variant and reason."}, []string{"flag", "variant", "reason"})
	if err := reg.Register(c); err != nil {
		return nil, err
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Flags{counter: c, logger: logger}, nil
}

func (f *Flags) Close() {
	if f != nil && f.registered {
		openfeature.Shutdown()
		f.registered = false
	}
}

func (f *Flags) CartSummary(ctx context.Context) (bool, string) {
	if f == nil {
		return false, "default"
	}
	if f.detailer == nil {
		f.count("default", "DISABLED")
		return false, "default"
	}
	d, err := f.detailer.BooleanValueDetails(ctx, cartSummaryKey, false, openfeature.NewEvaluationContext("", nil))
	if err != nil || d.ErrorCode != "" {
		f.count("default", "ERROR")
		return false, "default"
	}
	variant := "default"
	switch d.Variant {
	case "on":
		variant = "on"
	case "off":
		variant = "off"
	case "":
	default:
		variant = "other"
	}
	reason := reasonLabel(string(d.Reason))
	f.count(variant, reason)
	return d.Value, variant
}

func (f *Flags) count(variant, reason string) {
	f.counter.WithLabelValues(cartSummaryKey, variant, reason).Inc()
}

func reasonLabel(r string) string {
	switch r {
	case "STATIC", "DEFAULT", "TARGETING_MATCH", "SPLIT", "DISABLED", "CACHED", "UNKNOWN", "ERROR":
		return r
	default:
		return "UNKNOWN"
	}
}
