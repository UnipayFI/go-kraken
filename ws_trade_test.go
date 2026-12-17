package kraken

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/UnipayFI/go-kraken/client"
	"github.com/UnipayFI/go-kraken/common"
	"github.com/UnipayFI/go-kraken/internal/apitest"
	"github.com/gorilla/websocket"
	"github.com/shopspring/decimal"
)

const (
	wsTradePair = "BTC/USDT" // uses the account's USDT balance
	wsTradeQty  = "0.00005"
	wsFarBid    = "30000.0" // post-only buy far below market: rests, never fills
	wsFarBid2   = "29000.0"
	wsFarBid3   = "28000.0"
)

// TestWsAddOrderValidate runs unconditionally: it validates an order over the
// WebSocket order-entry connection without submitting it.
func TestWsAddOrderValidate(t *testing.T) {
	c := NewWebSocketClient(apitest.WsAuthOptions(t)...)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	tc, err := c.DialTrade(ctx)
	if err != nil {
		t.Fatalf("DialTrade: %v", err)
	}
	defer tc.Close()

	resp, err := tc.AddOrder(ctx, WsAddOrder{
		Symbol: wsTradePair, Side: OrderSideBuy, OrderType: OrderTypeLimit,
		OrderQty: decimal.RequireFromString(wsTradeQty), LimitPrice: decimal.RequireFromString(wsFarBid),
		PostOnly: true, Validate: true,
	})
	if err != nil {
		t.Fatalf("AddOrder(validate): %v", err)
	}
	if !resp.Success {
		t.Errorf("AddOrder(validate): success=false error=%q", resp.Error)
	}
	t.Logf("AddOrder(validate): OK success=%v", resp.Success)
}

// TestWsTradeLifecycle places real (tiny, large-cap, far-from-market) orders over
// the WebSocket order-entry connection to exercise the full surface, and
// concurrently verifies the executions channel decodes real order events. Gated
// behind KRAKEN_TEST_WRITE=1.
func TestWsTradeLifecycle(t *testing.T) {
	if os.Getenv("KRAKEN_TEST_WRITE") != "1" {
		t.Skip("set KRAKEN_TEST_WRITE=1 to run live WebSocket order tests (tiny, reversible)")
	}
	c := NewWebSocketClient(apitest.WsAuthOptions(t)...)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	qty := decimal.RequireFromString(wsTradeQty)

	// Watch the executions channel: a real order event must decode cleanly.
	execRes := make(chan error, 1)
	execDone, _, err := c.NewSubscribeExecutionsService().SetSnapOrders(true).Do(ctx, func(p *WsPush[[]WsExecution], e error) {
		if e != nil {
			trySend(execRes, e)
		} else if len(p.Data) > 0 && p.Data[0].OrderID != "" {
			trySend(execRes, nil)
		}
	})
	if err != nil {
		t.Fatalf("subscribe executions: %v", err)
	}
	defer close(execDone)

	tc, err := c.DialTrade(ctx)
	if err != nil {
		t.Fatalf("DialTrade: %v", err)
	}
	defer tc.Close()
	defer tc.CancelAll(context.Background())

	// 1. add_order (post-only limit far below market — rests, never fills).
	add, err := tc.AddOrder(ctx, WsAddOrder{
		Symbol: wsTradePair, Side: OrderSideBuy, OrderType: OrderTypeLimit,
		OrderQty: qty, LimitPrice: decimal.RequireFromString(wsFarBid), PostOnly: true,
	})
	if err != nil {
		t.Fatalf("AddOrder: %v", err)
	}
	if add.Result.OrderID == "" {
		t.Fatalf("AddOrder: no order_id: %+v", add.Result)
	}
	txid := add.Result.OrderID
	t.Logf("AddOrder: order_id=%s", txid)

	// 2. amend_order (move the resting price).
	amend, err := tc.AmendOrder(ctx, WsAmendOrder{
		OrderID: txid, LimitPrice: decimal.RequireFromString("31000.0"),
	})
	if err != nil {
		t.Fatalf("AmendOrder: %v", err)
	}
	t.Logf("AmendOrder: amend_id=%s", amend.Result.AmendID)

	// 3. edit_order (cancel-replace; new order id).
	edit, err := tc.EditOrder(ctx, WsEditOrder{
		OrderID: txid, Symbol: wsTradePair,
		OrderQty: decimal.RequireFromString("0.00006"), LimitPrice: decimal.RequireFromString(wsFarBid2),
	})
	if err != nil {
		t.Fatalf("EditOrder: %v", err)
	}
	if edit.Result.OriginalOrderID != txid || edit.Result.OrderID == "" {
		t.Errorf("EditOrder ids unexpected: %+v", edit.Result)
	}
	t.Logf("EditOrder: %s -> %s", edit.Result.OriginalOrderID, edit.Result.OrderID)
	editedTxID := edit.Result.OrderID

	// 4. cancel_order.
	cancel1, err := tc.CancelOrder(ctx, editedTxID)
	if err != nil {
		t.Fatalf("CancelOrder: %v", err)
	}
	t.Logf("CancelOrder: order_id=%s", cancel1.Result.OrderID)

	// 5. batch_add (two resting bids).
	batch, err := tc.BatchAdd(ctx, wsTradePair,
		WsAddOrder{Side: OrderSideBuy, OrderType: OrderTypeLimit, OrderQty: qty, LimitPrice: decimal.RequireFromString(wsFarBid2), PostOnly: true},
		WsAddOrder{Side: OrderSideBuy, OrderType: OrderTypeLimit, OrderQty: qty, LimitPrice: decimal.RequireFromString(wsFarBid3), PostOnly: true},
	)
	if err != nil {
		t.Fatalf("BatchAdd: %v", err)
	}
	var batchIDs []string
	for _, r := range batch.Result {
		if r.OrderID != "" {
			batchIDs = append(batchIDs, r.OrderID)
		}
	}
	t.Logf("BatchAdd: order_ids=%v", batchIDs)
	if len(batchIDs) != 2 {
		t.Errorf("BatchAdd: expected 2 order_ids, got %d", len(batchIDs))
	}

	// 6. batch_cancel.
	if len(batchIDs) > 0 {
		bc, err := tc.BatchCancel(ctx, batchIDs...)
		if err != nil {
			t.Fatalf("BatchCancel: %v", err)
		}
		if !bc.Success {
			t.Errorf("BatchCancel: success=false error=%q", bc.Error)
		}
		t.Logf("BatchCancel: success=%v", bc.Success)
	}

	// 7. cancel_all_orders_after (arm then disarm).
	after, err := tc.CancelAllOrdersAfter(ctx, 60)
	if err != nil {
		t.Fatalf("CancelAllOrdersAfter(arm): %v", err)
	}
	if after.Result.CurrentTime.IsZero() || after.Result.TriggerTime.IsZero() {
		t.Errorf("CancelAllOrdersAfter: zero times: %+v", after.Result)
	}
	t.Logf("CancelAllOrdersAfter: current=%s trigger=%s",
		after.Result.CurrentTime.Format(time.RFC3339), after.Result.TriggerTime.Format(time.RFC3339))
	if _, err := tc.CancelAllOrdersAfter(ctx, 0); err != nil {
		t.Fatalf("CancelAllOrdersAfter(disarm): %v", err)
	}

	// 8. cancel_all.
	all, err := tc.CancelAll(ctx)
	if err != nil {
		t.Fatalf("CancelAll: %v", err)
	}
	t.Logf("CancelAll: count=%d", all.Result.Count)

	// Confirm the executions channel delivered a decodable order event.
	select {
	case e := <-execRes:
		if e != nil {
			t.Errorf("executions decode: %v", e)
		} else {
			t.Log("executions: OK (real order event decoded cleanly)")
		}
	case <-time.After(5 * time.Second):
		t.Log("executions: no event surfaced in window (orders still verified via acks)")
	}
}

// TestWsAddCancelGroup verifies WebSocket v2 add_group and cancel_group wire
// encoding and response decoding offline against a mock WebSocket server.
func TestWsAddCancelGroup(t *testing.T) {
	upgrader := websocket.Upgrader{}
	var received []map[string]any
	addResultRaw := `{"group_id":"GA5JGQ-SBMRC-SCJ7J7","order_ids":["OZZW55-G2AYA-OXXN2K","OMATTZ-YLDI4-OSENIC","O6ELOG-74FY3-BIPGRN"]}`
	cancelResultRaw := `{"group_id":"GA5JGQ-SBMRC-SCJ7J7","order_ids":["OZZW55-G2AYA-OXXN2K","OMATTZ-YLDI4-OSENIC","O6ELOG-74FY3-BIPGRN"]}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req map[string]any
			if err := common.JSONUnmarshal(msg, &req); err != nil {
				return
			}
			received = append(received, req)
			method, _ := req["method"].(string)
			reqID := int64(req["req_id"].(float64))
			var resultJSON string
			switch method {
			case "add_group":
				resultJSON = addResultRaw
			case "cancel_group":
				resultJSON = cancelResultRaw
			default:
				continue
			}
			reply, _ := common.JSONMarshal(map[string]any{
				"method":   method,
				"req_id":   reqID,
				"result":   jsonRaw(resultJSON),
				"success":  true,
				"time_in":  "2026-12-17T14:15:07.197274Z",
				"time_out": "2026-12-17T14:15:07.205301Z",
			})
			if err := conn.WriteMessage(websocket.TextMessage, reply); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	c := NewWebSocketClient(client.WithWebSocketPrivateURL(wsURL))
	c.SetTokenFn(func(context.Context) (string, int64, error) {
		return "mock-ws-token", 900, nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tc, err := c.DialTrade(ctx)
	if err != nil {
		t.Fatalf("DialTrade: %v", err)
	}
	defer tc.Close()

	// 1. add_group (bracket with triggers, cl_ord_id, time_in_force).
	addResp, err := tc.AddGroup(ctx, WsAddGroup{
		GroupType: OrderGroupTypeBracket,
		PrimaryOrder: &WsGroupOrder{
			Symbol:        "BTC/USD",
			Side:          OrderSideBuy,
			OrderType:     OrderTypeLimit,
			OrderQty:      decimal.RequireFromString("1"),
			LimitPrice:    decimal.RequireFromString("50000"),
			TimeInForce:   TimeInForceGTC,
			PostOnly:      true,
			ClientOrderID: "ws-entry-1",
		},
		Orders: []WsGroupOrder{
			{
				Symbol:        "BTC/USD",
				Side:          OrderSideSell,
				OrderType:     OrderTypeTakeProfit,
				OrderQty:      decimal.RequireFromString("1"),
				Triggers:      &WsOrderTriggers{Price: decimal.RequireFromString("55000"), PriceType: "static"},
				ClientOrderID: "ws-tp-1",
			},
			{
				Symbol:         "BTC/USD",
				Side:           OrderSideSell,
				OrderType:      OrderTypeTrailingStopLimit,
				OrderQty:       decimal.RequireFromString("1"),
				LimitPrice:     decimal.Zero,
				LimitPriceType: "quote",
				Triggers:       &WsOrderTriggers{Reference: TriggerSignalIndex, Price: decimal.RequireFromString("50"), PriceType: "quote"},
				ClientOrderID:  "ws-sl-1",
			},
		},
	})
	if err != nil {
		t.Fatalf("AddGroup: %v", err)
	}
	apitest.AssertCovers(t, "WsAddGroupResult", []byte(addResultRaw), &addResp.Result)
	if addResp.Result.GroupID != "GA5JGQ-SBMRC-SCJ7J7" || len(addResp.Result.OrderIDs) != 3 {
		t.Errorf("unexpected AddGroup result: %+v", addResp.Result)
	}

	// 2. cancel_group.
	cancelResp, err := tc.CancelGroup(ctx, "GA5JGQ-SBMRC-SCJ7J7")
	if err != nil {
		t.Fatalf("CancelGroup: %v", err)
	}
	apitest.AssertCovers(t, "WsCancelGroupResult", []byte(cancelResultRaw), &cancelResp.Result)
	if cancelResp.Result.GroupID != "GA5JGQ-SBMRC-SCJ7J7" || len(cancelResp.Result.OrderIDs) != 3 {
		t.Errorf("unexpected CancelGroup result: %+v", cancelResp.Result)
	}

	if len(received) != 2 {
		t.Fatalf("received %d frames, want 2", len(received))
	}
	addParams := received[0]["params"].(map[string]any)
	if addParams["token"] != "mock-ws-token" || addParams["group_type"] != "bracket" {
		t.Errorf("unexpected add_group params: %#v", addParams)
	}
	prim := addParams["primary_order"].(map[string]any)
	if prim["time_in_force"] != "gtc" || prim["cl_ord_id"] != "ws-entry-1" || prim["limit_price"] != float64(50000) {
		t.Errorf("unexpected primary_order: %#v", prim)
	}
	orders := addParams["orders"].([]any)
	sl := orders[1].(map[string]any)
	if sl["limit_price"] != float64(0) || sl["limit_price_type"] != "quote" {
		t.Errorf("expected trailing-stop-limit zero offset to be preserved: %#v", sl)
	}
	trig := sl["triggers"].(map[string]any)
	if trig["reference"] != "index" || trig["price"] != float64(50) || trig["price_type"] != "quote" {
		t.Errorf("unexpected triggers: %#v", trig)
	}

	cancelParams := received[1]["params"].(map[string]any)
	if cancelParams["token"] != "mock-ws-token" || cancelParams["group_id"] != "GA5JGQ-SBMRC-SCJ7J7" {
		t.Errorf("unexpected cancel_group params: %#v", cancelParams)
	}
}
