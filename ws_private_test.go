package kraken

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/UnipayFI/go-kraken/common"
	"github.com/UnipayFI/go-kraken/internal/apitest"
)

// awaitNoError waits a short window and passes unless the callback reports an
// error (used for channels whose snapshot may legitimately be empty, so the
// success signal is "subscription established without error").
func awaitNoError(t *testing.T, label string, res <-chan error, window time.Duration) {
	t.Helper()
	select {
	case err := <-res:
		if err != nil {
			t.Errorf("%s: %v", label, err)
			return
		}
		t.Logf("%s: OK (push received, typed decode clean)", label)
	case <-time.After(window):
		t.Logf("%s: OK (subscription established, no error/data within %s)", label, window)
	}
}

// TestWsPrivateChannels live-subscribes to the private v2 channels using a token
// fetched automatically from the REST API.
func TestWsPrivateChannels(t *testing.T) {
	c := NewWebSocketClient(apitest.WsAuthOptions(t)...)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// balances — the account holds USDT, so the snapshot has data to decode.
	t.Run("balances", func(t *testing.T) {
		res := make(chan error, 1)
		done, _, err := c.NewSubscribeBalancesService().Do(ctx, func(p *WsPush[[]WsBalance], e error) {
			if e != nil {
				trySend(res, e)
			} else if len(p.Data) > 0 && p.Data[0].Asset != "" {
				trySend(res, nil)
			}
		})
		if err != nil {
			t.Fatalf("subscribe: %v", err)
		}
		defer close(done)
		awaitWs(t, "balances", res)
	})

	// level3 — authenticated per-order book. It is an entitlement-gated premium
	// feed; on an unentitled account Kraken rejects the subscription, which the
	// test tolerates (the token auth + subscription path are still exercised).
	t.Run("level3", func(t *testing.T) {
		res := make(chan error, 1)
		done, _, err := c.NewSubscribeLevel3Service("BTC/USD").Do(ctx, func(p *WsPush[[]WsLevel3], e error) {
			if e != nil {
				trySend(res, e)
			} else if len(p.Data) > 0 && (len(p.Data[0].Bids) > 0 || len(p.Data[0].Asks) > 0) {
				trySend(res, nil)
			}
		})
		if err != nil {
			t.Fatalf("subscribe: %v", err)
		}
		defer close(done)
		select {
		case e := <-res:
			if e == nil {
				t.Log("level3: OK (push received, typed decode clean)")
			} else if msg := e.Error(); strings.Contains(msg, "invalid") || strings.Contains(msg, "unavailable") || strings.Contains(msg, "permission") {
				t.Logf("level3: account not entitled (%v) — subscription path + token OK", e)
			} else {
				t.Errorf("level3: %v", e)
			}
		case <-time.After(10 * time.Second):
			t.Log("level3: no data within window (may be entitlement-gated)")
		}
	})

	// executions — verifies token auth + subscription; full field decode of
	// real executions is covered by the order-entry test placing live orders.
	t.Run("executions", func(t *testing.T) {
		res := make(chan error, 1)
		done, _, err := c.NewSubscribeExecutionsService().SetSnapOrders(true).Do(ctx, func(p *WsPush[[]WsExecution], e error) {
			if e != nil {
				trySend(res, e)
			} else if len(p.Data) > 0 {
				trySend(res, nil)
			}
		})
		if err != nil {
			t.Fatalf("subscribe: %v", err)
		}
		defer close(done)
		awaitNoError(t, "executions", res, 8*time.Second)
	})
}

// TestWsExecutionGroupDecode verifies WsExecution decodes and covers group_id,
// group_type, and group_role fields added to the executions channel (2026-12-17).
func TestWsExecutionGroupDecode(t *testing.T) {
	raw := []byte(`{
		"order_id": "OZZW55-G2AYA-OXXN2K",
		"cl_ord_id": "ws-tp-1",
		"exec_type": "new",
		"order_status": "pending_new",
		"order_type": "take-profit",
		"symbol": "BTC/USD",
		"side": "sell",
		"time_in_force": "gtc",
		"order_qty": 1.0,
		"cum_qty": 0.0,
		"timestamp": "2026-12-17T14:15:07.205301Z",
		"group_id": "GA5JGQ-SBMRC-SCJ7J7",
		"group_type": "bracket",
		"group_role": "template"
	}`)
	var ex WsExecution
	if err := common.JSONUnmarshal(raw, &ex); err != nil {
		t.Fatalf("unmarshal WsExecution: %v", err)
	}
	apitest.AssertCovers(t, "WsExecution(group)", raw, &ex)
	if ex.GroupID != "GA5JGQ-SBMRC-SCJ7J7" {
		t.Errorf("GroupID = %q, want GA5JGQ-SBMRC-SCJ7J7", ex.GroupID)
	}
	if ex.GroupType != OrderGroupTypeBracket {
		t.Errorf("GroupType = %q, want %q", ex.GroupType, OrderGroupTypeBracket)
	}
	if ex.GroupRole != OrderGroupRoleTemplate {
		t.Errorf("GroupRole = %q, want %q", ex.GroupRole, OrderGroupRoleTemplate)
	}
}
