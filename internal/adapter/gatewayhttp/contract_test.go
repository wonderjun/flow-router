package gatewayhttp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"flow-router/internal/adapter/adaptertest"
	"flow-router/internal/domain/billing"
)

// contractOrderFixture 是按网关 JSON 契约实现的最小内存订单夹具：
// POST /api/v1/auth/login 颁发令牌；POST /api/v1/billing/order 创建订单
// （金额取目录价）；POST /api/v1/billing/order/{id}/pay 发起支付；GET
// /api/v1/billing/order/{id} 第一次查询返回待支付、第二次起返回已支付
// （与 adaptertest.RunOrdersPaymentContract 的 demo 状态机一致）。
type contractOrderFixture struct {
	mu     sync.Mutex
	seq    int
	orders map[string]*contractOrderRow
}

type contractOrderRow struct {
	order      billing.Order
	queryCount int
}

// contractCatalogPrices 夹具目录价（分），与 fake 种子目录一致。
var contractCatalogPrices = map[string]int64{
	"plan-lite":   3990,
	"plan-pro":    11990,
	"pack-100":    1950,
	"pack-300":    5800,
	"pack-1000":   19200,
	"recharge-30": 3000,
}

func TestOrdersPaymentContractOverHTTP(t *testing.T) {
	fixture := &contractOrderFixture{orders: map[string]*contractOrderRow{}}
	server := httptest.NewServer(http.HandlerFunc(fixture.serve))
	t.Cleanup(server.Close)
	gateway, err := New(server.URL)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	adaptertest.RunOrdersPaymentContract(t, gateway)
}

// fixtureJSON 夹具自身的成功/业务信封输出（不依赖 testing.T 的 writeJSON）。
func fixtureJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func fixtureSuccess(w http.ResponseWriter, data any) {
	fixtureJSON(w, http.StatusOK, map[string]any{"code": 0, "status": "success", "message": "ok", "data": data})
}

func (f *contractOrderFixture) serve(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/api/v1/auth/login":
		f.serveLogin(w, r)
	case r.URL.Path == "/api/v1/billing/order" && r.Method == "POST":
		f.serveCreateOrder(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/v1/billing/order/") && strings.HasSuffix(r.URL.Path, "/pay") && r.Method == "POST":
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/billing/order/"), "/pay")
		f.serveCreatePayment(w, r, id)
	case strings.HasPrefix(r.URL.Path, "/api/v1/billing/order/") && r.Method == "GET":
		id := strings.TrimPrefix(r.URL.Path, "/api/v1/billing/order/")
		f.serveOrder(w, r, id)
	default:
		fixtureJSON(w, http.StatusNotFound, map[string]any{"code": 404, "message": "not found"})
	}
}

func (f *contractOrderFixture) serveLogin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		UserName string `json:"userName"`
		Password string `json:"password"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	if in.UserName == adaptertest.PrimaryUser && in.Password == adaptertest.PrimaryPassword {
		fixtureSuccess(w, map[string]any{"token": "at-contract", "refreshToken": "rt-contract"})
		return
	}
	fixtureJSON(w, http.StatusOK, map[string]any{"code": 1002, "message": "用户名或密码错误", "status": "error"})
}

func (f *contractOrderFixture) authenticate(r *http.Request) bool {
	return r.Header.Get("Authorization") == "Bearer at-contract"
}

func writeBusiness(w http.ResponseWriter, code int, message string) {
	fixtureJSON(w, http.StatusOK, map[string]any{"code": code, "message": message, "status": "error"})
}

func (f *contractOrderFixture) serveCreateOrder(w http.ResponseWriter, r *http.Request) {
	if !f.authenticate(r) {
		writeBusiness(w, 5003, "未登录")
		return
	}
	var in struct {
		OrderType   int    `json:"orderType"`
		PlanID      string `json:"planId"`
		PackID      string `json:"packId"`
		AmountCents int64  `json:"amountCents"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	var amount int64
	var ok bool
	order := billing.Order{
		OrderType:  in.OrderType,
		PlanID:     in.PlanID,
		PackID:     in.PackID,
		PayStatus:  billing.PayStatusPending,
		PayChannel: "jianpay",
	}
	switch in.OrderType {
	case billing.OrderTypeNew, billing.OrderTypeRenew, billing.OrderTypeUpgrade:
		amount, ok = contractCatalogPrices[in.PlanID]
	case billing.OrderTypePack, billing.OrderTypeRecharge:
		// 自定义金额充值（orderType=5 且 amountCents > 0）：packId 可不传，
		// 金额即订单金额；整数元口径（须整百）范围 1000–1,000,000 分，
		// 越界/非整百业务错误 3037。
		if in.OrderType == billing.OrderTypeRecharge && in.AmountCents > 0 {
			if in.AmountCents%100 != 0 || in.AmountCents < 1000 || in.AmountCents > 1_000_000 {
				writeBusiness(w, 3037, "充值金额非法，最低 10 元")
				return
			}
			order.PackID = ""
			amount, ok = in.AmountCents, true
			break
		}
		amount, ok = contractCatalogPrices[in.PackID]
	default:
		writeBusiness(w, 1001, "订单类型非法")
		return
	}
	if !ok {
		writeBusiness(w, 1004, "订单标的不存在")
		return
	}
	f.mu.Lock()
	f.seq++
	order.OrderID = "order-" + strings.Repeat("0", 5-len(intString(f.seq))) + intString(f.seq)
	order.AmountCents = amount
	order.FeeCents = 59
	order.CreatedAt = time.Now().Truncate(time.Second).UTC()
	f.orders[order.OrderID] = &contractOrderRow{order: order}
	f.mu.Unlock()
	fixtureSuccess(w, order)
}

func (f *contractOrderFixture) serveCreatePayment(w http.ResponseWriter, r *http.Request, orderID string) {
	if !f.authenticate(r) {
		writeBusiness(w, 5003, "未登录")
		return
	}
	f.mu.Lock()
	row, exists := f.orders[orderID]
	f.mu.Unlock()
	if !exists {
		writeBusiness(w, 1004, "订单不存在")
		return
	}
	now := time.Now().Truncate(time.Second).UTC()
	fixtureSuccess(w, billing.PaymentCheckout{
		OrderID:      orderID,
		OrderType:    row.order.OrderType,
		AmountCents:  row.order.AmountCents,
		FeeCents:     row.order.FeeCents,
		PayURL:       "https://pay.example.test/cashier/" + orderID,
		PayQrcodeURL: "https://pay.example.test/qrcode/" + orderID + ".png",
		PayExpireAt:  now.Add(15 * time.Minute),
		ServerTime:   now.Unix(),
	})
}

func (f *contractOrderFixture) serveOrder(w http.ResponseWriter, r *http.Request, orderID string) {
	if !f.authenticate(r) {
		writeBusiness(w, 5003, "未登录")
		return
	}
	f.mu.Lock()
	row, exists := f.orders[orderID]
	if exists {
		row.queryCount++
		if row.queryCount >= 2 && row.order.PayStatus == billing.PayStatusPending {
			row.order.PayStatus = billing.PayStatusPaid
			paidAt := time.Now().Truncate(time.Second).UTC()
			row.order.PaidAt = &paidAt
		}
		out := row.order
		row = &contractOrderRow{order: out}
	}
	f.mu.Unlock()
	if !exists {
		writeBusiness(w, 1004, "订单不存在")
		return
	}
	fixtureSuccess(w, row.order)
}

func intString(n int) string {
	if n == 0 {
		return "0"
	}
	s := ""
	for n > 0 {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	return s
}
