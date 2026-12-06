package handler

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/user/shopping-cart-basket/internal/auth"
	"github.com/user/shopping-cart-basket/internal/config"
	"github.com/user/shopping-cart-basket/internal/flags"
	"github.com/user/shopping-cart-basket/internal/model"
	"github.com/user/shopping-cart-basket/internal/repository"
	"github.com/user/shopping-cart-basket/internal/service"
	"github.com/user/shopping-cart-basket/pkg/response"
	"go.uber.org/zap"
)

type testRepo struct {
	cart   *model.Cart
	getErr error
}

func (r *testRepo) Get(context.Context, string) (*model.Cart, error) { return r.cart, r.getErr }
func (*testRepo) Save(context.Context, *model.Cart) error            { return nil }
func (*testRepo) Delete(context.Context, string) error               { return nil }
func (*testRepo) Exists(context.Context, string) (bool, error)       { return true, nil }

type testPublisher struct{}

func (testPublisher) Publish(context.Context, *model.EventEnvelope) error { return nil }

type testFlags struct {
	on      bool
	variant string
	calls   int
}

func (f *testFlags) CartSummary(context.Context) (bool, string) { f.calls++; return f.on, f.variant }

func sampleCart() *model.Cart {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return &model.Cart{ID: "cart", CustomerID: "customer", Items: []model.CartItem{{ID: "a", ProductID: "p1", Name: "one", Quantity: 2, UnitPrice: 1, SubTotal: 2}, {ID: "b", ProductID: "p2", Name: "two", Quantity: 3, UnitPrice: 2, SubTotal: 6}}, TotalAmount: 8, Currency: "USD", CreatedAt: now, UpdatedAt: now, ExpiresAt: now.Add(time.Hour)}
}
func setupCart(t *testing.T, reg *prometheus.Registry, cart *model.Cart, getErr error, f CartFlags, m *CartMetrics, customer bool) (*httptest.ResponseRecorder, *prometheus.Registry) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	if reg == nil {
		reg = prometheus.NewRegistry()
	}
	repo := &testRepo{cart: cart, getErr: getErr}
	svc := service.NewCartService(repo, testPublisher{}, time.Hour, time.Hour, zap.NewNop())
	h := NewCartHandler(svc, (*auth.GuestTokenManager)(nil), f, m, zap.NewNop())
	r := gin.New()
	if customer {
		r.Use(func(c *gin.Context) { SetCustomerID(c, "customer"); c.Next() })
	}
	r.GET("/cart", h.GetCart)
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/cart", nil)
	r.ServeHTTP(w, req)
	return w, reg
}
func cartMetricCount(t *testing.T, reg *prometheus.Registry, variant, status string) uint64 {
	t.Helper()
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() == "basket_cart_get_duration_seconds" {
			for _, m := range mf.Metric {
				v, s := "", ""
				for _, l := range m.Label {
					if l.GetName() == "flag_variant" {
						v = l.GetValue()
					} else if l.GetName() == "status_class" {
						s = l.GetValue()
					}
				}
				if v == variant && s == status {
					return m.GetHistogram().GetSampleCount()
				}
			}
		}
	}
	return 0
}

func TestGetCart_FlagOnAddsSummary(t *testing.T) {
	f := &testFlags{on: true, variant: "on"}
	reg := prometheus.NewRegistry()
	m, err := NewCartMetrics(reg)
	if err != nil {
		t.Fatal(err)
	}
	w, _ := setupCart(t, nil, sampleCart(), nil, f, m, true)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	for _, key := range []string{`"id"`, `"customerId"`, `"items"`, `"itemCount"`, `"totalAmount"`, `"currency"`, `"createdAt"`, `"updatedAt"`, `"expiresAt"`, `"summary":{"itemCount":5,"distinctItems":2}`} {
		if !strings.Contains(w.Body.String(), key) {
			t.Errorf("missing %s in %s", key, w.Body)
		}
	}
	if f.calls != 1 {
		t.Fatalf("calls %d", f.calls)
	}
	empty := sampleCart()
	empty.Items = []model.CartItem{}
	f2 := &testFlags{on: true, variant: "on"}
	w, _ = setupCart(t, nil, empty, nil, f2, nil, true)
	if !strings.Contains(w.Body.String(), `"summary":{"itemCount":0,"distinctItems":0}`) {
		t.Fatalf("empty summary missing: %s", w.Body)
	}
}

func TestGetCart_FlagOffIsByteIdentical(t *testing.T) {
	cart := sampleCart()
	expected := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(expected)
	c.Request = httptest.NewRequest("GET", "/cart", nil)
	response.Success(c, cart.ToResponse())
	want := expected.Body.String()
	for _, tc := range []struct {
		name string
		f    CartFlags
	}{{"off", &testFlags{variant: "off"}}, {"default", &testFlags{variant: "default"}}, {"nil", nil}} {
		t.Run(tc.name, func(t *testing.T) {
			w, _ := setupCart(t, nil, cart, nil, tc.f, nil, true)
			if w.Body.String() != want {
				t.Fatalf("body differs\n got %s\nwant %s", w.Body, want)
			}
		})
	}
	r := prometheus.NewRegistry()
	unconfigured, err := flags.New(&config.Config{FlagdHost: ""}, r, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	w, _ := setupCart(t, nil, cart, nil, unconfigured, nil, true)
	if w.Body.String() != want {
		t.Fatalf("unconfigured body differs\n%s\n%s", w.Body, want)
	}
}

func TestGetCart_NoEvaluationOn401And500(t *testing.T) {
	f := &testFlags{on: true, variant: "on"}
	reg := prometheus.NewRegistry()
	m, err := NewCartMetrics(reg)
	if err != nil {
		t.Fatal(err)
	}
	w, _ := setupCart(t, reg, sampleCart(), nil, f, m, false)
	if w.Code != 401 || f.calls != 0 {
		t.Fatalf("401 result %d calls %d", w.Code, f.calls)
	}
	w, reg = setupCart(t, reg, nil, errors.New("repo failure"), f, m, true)
	if w.Code != 500 || f.calls != 0 {
		t.Fatalf("500 result %d calls %d", w.Code, f.calls)
	}
	if cartMetricCount(t, reg, "default", "4xx") != 1 || cartMetricCount(t, reg, "default", "5xx") != 1 {
		t.Fatal("error metrics absent")
	}
	_ = repository.ErrCartNotFound
}

func TestGetCart_DurationByVariant(t *testing.T) {
	reg := prometheus.NewRegistry()
	m, err := NewCartMetrics(reg)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"on", "off", "blue"} {
		f := &testFlags{on: v == "on", variant: v}
		w, _ := setupCart(t, reg, sampleCart(), nil, f, m, true)
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
	}
	for _, v := range []string{"on", "off", "other"} {
		if cartMetricCount(t, reg, v, "2xx") != 1 {
			t.Errorf("missing %s metric", v)
		}
	}
	for _, mf := range mustGather(t, reg) {
		if mf.GetName() == "basket_cart_get_duration_seconds" {
			for _, mm := range mf.Metric {
				for _, l := range mm.Label {
					if l.GetName() == "flag_variant" && l.GetValue() == "blue" {
						t.Fatal("unbounded variant")
					}
				}
			}
		}
	}
	w, _ := setupCart(t, nil, sampleCart(), nil, &testFlags{on: true, variant: "on"}, nil, true)
	if w.Code != 200 {
		t.Fatal("nil metrics panicked")
	}
}
func mustGather(t *testing.T, r *prometheus.Registry) []*dto.MetricFamily {
	t.Helper()
	m, e := r.Gather()
	if e != nil {
		t.Fatal(e)
	}
	return m
}

var _ repository.CartRepository = (*testRepo)(nil)
