package flags

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/open-feature/go-sdk/openfeature"
	"github.com/open-feature/go-sdk/openfeature/memprovider"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/user/shopping-cart-basket/internal/config"
	"go.uber.org/zap"
)

type fakeDetailer struct {
	details openfeature.BooleanEvaluationDetails
	err     error
}

func (d fakeDetailer) BooleanValueDetails(context.Context, string, bool, openfeature.EvaluationContext, ...openfeature.Option) (openfeature.BooleanEvaluationDetails, error) {
	return d.details, d.err
}

func testFlags(t *testing.T, d BooleanDetailer) (*Flags, *prometheus.Registry) {
	t.Helper()
	r := prometheus.NewRegistry()
	f, err := NewWithDetailer(d, r, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	return f, r
}
func metric(t *testing.T, r *prometheus.Registry, labels ...string) float64 {
	t.Helper()
	families, err := r.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range families {
		if mf.GetName() == "basket_flag_evaluations_total" {
			for _, s := range mf.Metric {
				ok := true
				for i, n := range []string{"flag", "variant", "reason"} {
					found := ""
					for _, l := range s.Label {
						if l.GetName() == n {
							found = l.GetValue()
						}
					}
					if found != labels[i] {
						ok = false
					}
				}
				if ok {
					return s.GetCounter().GetValue()
				}
			}
		}
	}
	return 0
}

func TestCartSummary_NoHostRegistersNoProviderAndCountsDisabled(t *testing.T) {
	openfeature.Shutdown()
	t.Cleanup(openfeature.Shutdown)
	r := prometheus.NewRegistry()
	f, err := New(&config.Config{FlagdHost: ""}, r, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	on, v := f.CartSummary(context.Background())
	if on || v != "default" {
		t.Fatalf("got %v %q", on, v)
	}
	if got := metric(t, r, "basket-cart-summary", "default", "DISABLED"); got != 1 {
		t.Fatalf("count %v", got)
	}
	if got := openfeature.ProviderMetadata().Name; got != "NoopProvider" {
		t.Fatalf("provider %q", got)
	}
}

func TestCartSummary_InMemoryProviderOnAndOff(t *testing.T) {
	openfeature.Shutdown()
	t.Cleanup(openfeature.Shutdown)
	for _, tc := range []struct {
		v  string
		on bool
	}{{"on", true}, {"off", false}} {
		t.Run(tc.v, func(t *testing.T) {
			p := memprovider.NewInMemoryProvider(map[string]memprovider.InMemoryFlag{cartSummaryKey: {Key: cartSummaryKey, State: memprovider.Enabled, DefaultVariant: tc.v, Variants: map[string]any{"on": true, "off": false}}})
			if err := openfeature.SetProviderAndWait(p); err != nil {
				t.Fatal(err)
			}
			r := prometheus.NewRegistry()
			f, err := NewWithDetailer(openfeature.NewDefaultClient(), r, zap.NewNop())
			if err != nil {
				t.Fatal(err)
			}
			on, v := f.CartSummary(context.Background())
			if on != tc.on || v != tc.v {
				t.Fatalf("got %v %q", on, v)
			}
			if tc.on && metric(t, r, "basket-cart-summary", "on", "STATIC") != 1 {
				t.Fatal("STATIC not counted")
			}
		})
	}
}

func TestCartSummary_ErrorCountsDefaultError(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code openfeature.ErrorCode
	}{{"error", errors.New("no"), ""}, {"code", nil, openfeature.ProviderNotReadyCode}} {
		t.Run(tc.name, func(t *testing.T) {
			d := openfeature.BooleanEvaluationDetails{Value: true}
			d.ResolutionDetail.Variant = "on"
			d.ErrorCode = tc.code
			f, r := testFlags(t, fakeDetailer{d, tc.err})
			on, v := f.CartSummary(context.Background())
			if on || v != "default" {
				t.Fatalf("got %v %q", on, v)
			}
			if metric(t, r, "basket-cart-summary", "default", "ERROR") != 1 {
				t.Fatal("ERROR not counted")
			}
		})
	}
}

func TestCartSummary_LabelsBounded(t *testing.T) {
	for _, tc := range []struct {
		v            string
		reason       openfeature.Reason
		wantv, wantr string
		value        bool
	}{{"blue", "WEIRD", "other", "UNKNOWN", true}, {"", "DEFAULT", "default", "DEFAULT", false}, {"on", "CACHED", "on", "CACHED", true}} {
		t.Run(tc.wantv+tc.wantr, func(t *testing.T) {
			d := openfeature.BooleanEvaluationDetails{Value: tc.value}
			d.ResolutionDetail.Variant = tc.v
			d.Reason = tc.reason
			f, r := testFlags(t, fakeDetailer{details: d})
			got, v := f.CartSummary(context.Background())
			if got != tc.value || v != tc.wantv {
				t.Fatalf("got %v %q", got, v)
			}
			if metric(t, r, "basket-cart-summary", tc.wantv, tc.wantr) != 1 {
				t.Fatal("series not counted")
			}
			families, err := r.Gather()
			if err != nil {
				t.Fatal(err)
			}
			for _, family := range families {
				if family.GetName() != "basket_flag_evaluations_total" {
					continue
				}
				for _, sample := range family.Metric {
					labels := map[string]string{}
					for _, label := range sample.Label {
						labels[label.GetName()] = label.GetValue()
					}
					if labels["variant"] == "blue" || labels["reason"] == "WEIRD" {
						t.Fatalf("unbounded labels exported: %v", labels)
					}
				}
			}
		})
	}
}

func TestNew_UnreachableHostReturnsQuicklyAndDefaults(t *testing.T) {
	openfeature.Shutdown()
	t.Cleanup(openfeature.Shutdown)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, e := ln.Accept()
			if e != nil {
				return
			}
			go func() { defer c.Close(); select {} }()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	r := prometheus.NewRegistry()
	start := time.Now()
	f, err := New(&config.Config{FlagdHost: "127.0.0.1", FlagdPort: port}, r, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 200*time.Millisecond {
		t.Fatal("New blocked")
	}
	if got := openfeature.ProviderMetadata().Name; got != "flagd" {
		t.Fatalf("provider %q", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	done := make(chan struct{})
	var on bool
	var v string
	go func() { on, v = f.CartSummary(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("evaluation blocked")
	}
	if on || v != "default" {
		t.Fatalf("got %v %q", on, v)
	}
	if metric(t, r, "basket-cart-summary", "default", "ERROR") != 1 {
		t.Fatal("ERROR not counted")
	}
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := closed.Addr().(*net.TCPAddr).Port
	_ = closed.Close()
	t.Run("closed port", func(t *testing.T) {
		openfeature.Shutdown()
		start := time.Now()
		cf, e := New(&config.Config{FlagdHost: "127.0.0.1", FlagdPort: closedPort}, prometheus.NewRegistry(), zap.NewNop())
		if e != nil {
			t.Fatal(e)
		}
		if time.Since(start) > 200*time.Millisecond {
			t.Fatal("New blocked")
		}
		on, v := cf.CartSummary(context.Background())
		if on || v != "default" {
			t.Fatalf("got %v %q", on, v)
		}
	})
}
