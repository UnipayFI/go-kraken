package kraken

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/UnipayFI/go-kraken/common"
	"github.com/UnipayFI/go-kraken/internal/apitest"
	"github.com/shopspring/decimal"
)

// pace throttles between private calls to stay under Kraken's per-key rate
// counter when a test fires many signed requests in a row.
func pace() { time.Sleep(1 * time.Second) }

// TestAccountData exercises every private account-data endpoint against the live
// Kraken API and verifies the typed structs cover the fields returned.
func TestAccountData(t *testing.T) {
	c := NewClient(apitest.AuthOptions(t)...)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	// 1. Get Account Balance.
	{
		raw := apitest.FetchRawPost(t, c, ctx, "/0/private/Balance", nil)
		resp, err := c.NewGetAccountBalanceService().Do(ctx)
		if err != nil {
			t.Fatalf("Balance: %v", err)
		}
		apitest.AssertCovers(t, "Balance", raw, resp)
		t.Logf("Balance: %d asset(s)", len(resp))
		pace()

		// assetVersion=1 keys balances by display names (2026-12-01).
		raw = apitest.FetchRawPost(t, c, ctx, "/0/private/Balance", map[string]string{"assetVersion": "1"})
		display, err := c.NewGetAccountBalanceService().SetAssetVersion(1).Do(ctx)
		if err != nil {
			t.Fatalf("Balance(assetVersion=1): %v", err)
		}
		apitest.AssertCovers(t, "Balance(assetVersion=1)", raw, display)
		t.Logf("Balance(assetVersion=1): %d asset(s)", len(display))
		pace()
	}

	// 2. Get Extended Balance.
	{
		raw := apitest.FetchRawPost(t, c, ctx, "/0/private/BalanceEx", nil)
		resp, err := c.NewGetExtendedBalanceService().Do(ctx)
		if err != nil {
			t.Fatalf("BalanceEx: %v", err)
		}
		apitest.AssertCovers(t, "BalanceEx", raw, resp)
		pace()
	}

	// 3. Get Trade Balance.
	{
		raw := apitest.FetchRawPost(t, c, ctx, "/0/private/TradeBalance", nil)
		resp, err := c.NewGetTradeBalanceService().Do(ctx)
		if err != nil {
			t.Fatalf("TradeBalance: %v", err)
		}
		apitest.AssertCovers(t, "TradeBalance", raw, resp)
		pace()
	}

	// 4. Get Open Orders.
	{
		raw := apitest.FetchRawPost(t, c, ctx, "/0/private/OpenOrders", nil)
		resp, err := c.NewGetOpenOrdersService().Do(ctx)
		if err != nil {
			t.Fatalf("OpenOrders: %v", err)
		}
		apitest.AssertCovers(t, "OpenOrders", raw, resp)
		t.Logf("OpenOrders: %d open", len(resp.Open))
		pace()

		// Cursor pagination (2026-09-30).
		params := map[string]string{"with_cursor": "true", "limit": "1"}
		raw = apitest.FetchRawPost(t, c, ctx, "/0/private/OpenOrders", params)
		page, err := c.NewGetOpenOrdersService().SetWithCursor(true).SetLimit(1).Do(ctx)
		if err != nil {
			t.Fatalf("OpenOrders(cursor): %v", err)
		}
		apitest.AssertCovers(t, "OpenOrders(cursor)", raw, page)
		if len(page.Open) > 1 {
			t.Errorf("OpenOrders(cursor): limit=1 returned %d orders", len(page.Open))
		}
		pace()

		// aclass filter (2026-12-01).
		params = map[string]string{"aclass": "tokenized_asset"}
		raw = apitest.FetchRawPost(t, c, ctx, "/0/private/OpenOrders", params)
		filtered, err := c.NewGetOpenOrdersService().SetAssetClass("tokenized_asset").Do(ctx)
		if err != nil {
			t.Fatalf("OpenOrders(aclass): %v", err)
		}
		apitest.AssertCovers(t, "OpenOrders(aclass)", raw, filtered)
		pace()
	}

	// 5. Get Closed Orders (also yields a txid for QueryOrders / OrderAmends).
	var closedTxID string
	{
		raw := apitest.FetchRawPost(t, c, ctx, "/0/private/ClosedOrders", nil)
		resp, err := c.NewGetClosedOrdersService().Do(ctx)
		if err != nil {
			t.Fatalf("ClosedOrders: %v", err)
		}
		apitest.AssertCovers(t, "ClosedOrders", raw, resp)
		for txid := range resp.Closed {
			closedTxID = txid
			break
		}
		t.Logf("ClosedOrders: count=%d sample=%s", resp.Count, closedTxID)
		pace()

		// Cursor pagination (2026-09-30): walk two pages and check they don't overlap.
		raw = apitest.FetchRawPost(t, c, ctx, "/0/private/ClosedOrders", map[string]string{"with_cursor": "true"})
		page, err := c.NewGetClosedOrdersService().SetWithCursor(true).Do(ctx)
		if err != nil {
			t.Fatalf("ClosedOrders(cursor): %v", err)
		}
		apitest.AssertCovers(t, "ClosedOrders(cursor)", raw, page)
		pace()
		if page.Cursor.Next != "" {
			next, err := c.NewGetClosedOrdersService().SetWithCursor(true).SetCursor(page.Cursor.Next).Do(ctx)
			if err != nil {
				t.Fatalf("ClosedOrders(cursor page 2): %v", err)
			}
			for txid := range next.Closed {
				if _, dup := page.Closed[txid]; dup {
					t.Errorf("ClosedOrders(cursor): %s on both pages", txid)
				}
			}
			pace()
		}
		t.Logf("ClosedOrders(cursor): %d order(s), next=%q", len(page.Closed), page.Cursor.Next)
	}

	// 6. Query Orders Info.
	if closedTxID != "" {
		params := map[string]string{"txid": closedTxID}
		raw := apitest.FetchRawPost(t, c, ctx, "/0/private/QueryOrders", params)
		resp, err := c.NewQueryOrdersService(closedTxID).Do(ctx)
		if err != nil {
			t.Fatalf("QueryOrders: %v", err)
		}
		apitest.AssertCovers(t, "QueryOrders", raw, resp)
		order, ok := resp[closedTxID]
		if !ok {
			t.Errorf("QueryOrders missing %s", closedTxID)
		}
		pace()

		// cl_ord_id filter (2026-09-30), when the sample order carries one.
		if order.ClientOrderID != "" {
			filtered, err := c.NewQueryOrdersService(closedTxID).SetClientOrderID(order.ClientOrderID).Do(ctx)
			if err != nil {
				t.Fatalf("QueryOrders(cl_ord_id): %v", err)
			}
			for txid, o := range filtered {
				if o.ClientOrderID != order.ClientOrderID {
					t.Errorf("QueryOrders(cl_ord_id): %s cl_ord_id=%q, want %q", txid, o.ClientOrderID, order.ClientOrderID)
				}
			}
			pace()
		}
	} else {
		t.Log("QueryOrders: no closed order to query; skipped")
	}

	// 7. Get Order Amends (top-level shape; field-level checked in trade test).
	if closedTxID != "" {
		raw := apitest.FetchRawPost(t, c, ctx, "/0/private/OrderAmends", map[string]string{"order_id": closedTxID})
		resp, err := c.NewGetOrderAmendsService(closedTxID).Do(ctx)
		if err != nil {
			t.Fatalf("OrderAmends: %v", err)
		}
		apitest.AssertCovers(t, "OrderAmends", raw, resp)
		t.Logf("OrderAmends: count=%d", resp.Count)
		pace()
	}

	// 8. Get Trades History (also yields a trade txid for QueryTrades).
	var tradeTxID string
	{
		raw := apitest.FetchRawPost(t, c, ctx, "/0/private/TradesHistory", nil)
		resp, err := c.NewGetTradesHistoryService().Do(ctx)
		if err != nil {
			t.Fatalf("TradesHistory: %v", err)
		}
		apitest.AssertCovers(t, "TradesHistory", raw, resp)
		for txid := range resp.Trades {
			tradeTxID = txid
			break
		}
		t.Logf("TradesHistory: count=%d", resp.Count)
		pace()

		// pair/aclass/limit filters (2026-07-14).
		params := map[string]string{"pair": "XXBTZUSD", "aclass": "forex", "limit": "1"}
		raw = apitest.FetchRawPost(t, c, ctx, "/0/private/TradesHistory", params)
		filtered, err := c.NewGetTradesHistoryService().
			SetPair("XXBTZUSD").
			SetAssetClass("forex").
			SetLimit(1).
			Do(ctx)
		if err != nil {
			t.Fatalf("TradesHistory(filtered): %v", err)
		}
		apitest.AssertCovers(t, "TradesHistory(filtered)", raw, filtered)
		if len(filtered.Trades) > 1 {
			t.Errorf("TradesHistory(filtered): limit=1 returned %d trades", len(filtered.Trades))
		}
		for txid, tr := range filtered.Trades {
			if tr.Pair != "XXBTZUSD" {
				t.Errorf("TradesHistory(filtered): %s pair=%q, want XXBTZUSD", txid, tr.Pair)
			}
		}
		t.Logf("TradesHistory(filtered): %d trade(s)", len(filtered.Trades))
		pace()

		// Cursor pagination (2026-09-30): walk two one-trade pages.
		params = map[string]string{"with_cursor": "true", "limit": "1"}
		raw = apitest.FetchRawPost(t, c, ctx, "/0/private/TradesHistory", params)
		page, err := c.NewGetTradesHistoryService().SetWithCursor(true).SetLimit(1).Do(ctx)
		if err != nil {
			t.Fatalf("TradesHistory(cursor): %v", err)
		}
		apitest.AssertCovers(t, "TradesHistory(cursor)", raw, page)
		pace()
		if page.Cursor.Next != "" {
			next, err := c.NewGetTradesHistoryService().SetWithCursor(true).SetLimit(1).SetCursor(page.Cursor.Next).Do(ctx)
			if err != nil {
				t.Fatalf("TradesHistory(cursor page 2): %v", err)
			}
			for txid := range next.Trades {
				if _, dup := page.Trades[txid]; dup {
					t.Errorf("TradesHistory(cursor): %s on both pages", txid)
				}
			}
			pace()
		}
		t.Logf("TradesHistory(cursor): %d trade(s), next=%q", len(page.Trades), page.Cursor.Next)
	}

	// 9. Query Trades Info, with the ledgers option (2026-09-30) when there is a
	// real trade to query; otherwise path+signing only (deep field check in the
	// trade test).
	if tradeTxID != "" {
		params := map[string]string{"txid": tradeTxID, "ledgers": "true"}
		raw := apitest.FetchRawPost(t, c, ctx, "/0/private/QueryTrades", params)
		resp, err := c.NewQueryTradesService(tradeTxID).SetLedgers(true).Do(ctx)
		if err != nil {
			t.Fatalf("QueryTrades: %v", err)
		}
		apitest.AssertCovers(t, "QueryTrades", raw, resp)
		if tr, ok := resp[tradeTxID]; !ok {
			t.Errorf("QueryTrades missing %s", tradeTxID)
		} else if len(tr.Ledgers) == 0 {
			t.Errorf("QueryTrades(ledgers): %s returned no ledger ids", tradeTxID)
		}
		pace()
	} else {
		trades, err := c.NewQueryTradesService("AAAAAA-BBBBB-CCCCCC").Do(ctx)
		if err != nil {
			if !apitest.Tolerable(t, "QueryTrades", err, "Invalid arguments", "Invalid order", "Unknown") {
				t.Fatalf("QueryTrades: %v", err)
			}
		} else {
			t.Logf("QueryTrades: OK (%d trades); deep field check in trade lifecycle test", len(trades))
		}
		pace()
	}

	// 10. Get Open Positions.
	{
		raw := apitest.FetchRawPost(t, c, ctx, "/0/private/OpenPositions", nil)
		resp, err := c.NewGetOpenPositionsService().Do(ctx)
		if err != nil {
			t.Fatalf("OpenPositions: %v", err)
		}
		// Empty map for a spot-only account; coverage is trivial but the call
		// and signing are exercised.
		apitest.AssertCovers(t, "OpenPositions", raw, resp)
		t.Logf("OpenPositions: %d", len(resp))
		pace()

		// Consolidated (list) response (2026-09-30).
		params := map[string]string{"consolidation": "market", "docalcs": "true"}
		raw = apitest.FetchRawPost(t, c, ctx, "/0/private/OpenPositions", params)
		consolidated, err := c.NewGetOpenPositionsService().SetDoCalcs(true).DoConsolidated(ctx)
		if err != nil {
			t.Fatalf("OpenPositions(consolidated): %v (raw %s)", err, raw)
		}
		apitest.AssertCovers(t, "OpenPositions(consolidated)", raw, consolidated)
		t.Logf("OpenPositions(consolidated): %d pair(s)", len(consolidated))
		pace()
	}

	// 11. Get Ledgers Info (also yields a ledger id for QueryLedgers).
	var ledgerID string
	{
		raw := apitest.FetchRawPost(t, c, ctx, "/0/private/Ledgers", nil)
		resp, err := c.NewGetLedgersService().Do(ctx)
		if err != nil {
			t.Fatalf("Ledgers: %v", err)
		}
		apitest.AssertCovers(t, "Ledgers", raw, resp)
		for id := range resp.Ledger {
			ledgerID = id
			break
		}
		t.Logf("Ledgers: count=%d sample=%s", resp.Count, ledgerID)
		pace()

		// Cursor pagination (2026-10-06): walk two pages and check they don't overlap.
		raw = apitest.FetchRawPost(t, c, ctx, "/0/private/Ledgers", map[string]string{"with_cursor": "true"})
		page, err := c.NewGetLedgersService().SetWithCursor(true).Do(ctx)
		if err != nil {
			t.Fatalf("Ledgers(cursor): %v", err)
		}
		apitest.AssertCovers(t, "Ledgers(cursor)", raw, page)
		pace()
		if page.Cursor.Next != "" {
			next, err := c.NewGetLedgersService().SetWithCursor(true).SetCursor(page.Cursor.Next).Do(ctx)
			if err != nil {
				t.Fatalf("Ledgers(cursor page 2): %v", err)
			}
			for id := range next.Ledger {
				if _, dup := page.Ledger[id]; dup {
					t.Errorf("Ledgers(cursor): %s on both pages", id)
				}
			}
			pace()
		}
		t.Logf("Ledgers(cursor): %d entr(ies), next=%q", len(page.Ledger), page.Cursor.Next)

		// Quote valuation + refids filter (2026-12-10, JSON POST).
		quoteBody := map[string]any{"quote": map[string]any{"asset": "USD", "aclass": "currency"}, "with_cursor": true}
		raw = apitest.FetchRawPostJSON(t, c, ctx, "/0/private/Ledgers", quoteBody)
		quoted, err := c.NewGetLedgersService().SetWithCursor(true).SetQuote(LedgerQuote{Asset: "USD"}).Do(ctx)
		if err != nil {
			t.Fatalf("Ledgers(quote): %v", err)
		}
		apitest.AssertCovers(t, "Ledgers(quote)", raw, quoted)
		pace()

		if tradeTxID != "" {
			refBody := map[string]any{
				"refids": []map[string]any{{"type": "trade", "id": tradeTxID}},
			}
			raw = apitest.FetchRawPostJSON(t, c, ctx, "/0/private/Ledgers", refBody)
			byRef, err := c.NewGetLedgersService().SetRefIDs(LedgerRefID{Type: LedgerRefTypeTrade, ID: tradeTxID}).Do(ctx)
			if err != nil {
				t.Fatalf("Ledgers(refids): %v", err)
			}
			apitest.AssertCovers(t, "Ledgers(refids)", raw, byRef)
			for id, entry := range byRef.Ledger {
				if entry.RefID != tradeTxID {
					t.Errorf("Ledgers(refids): entry %s has refid %q, want %q", id, entry.RefID, tradeTxID)
				}
			}
			pace()
		}
	}

	// 12. Query Ledgers.
	if ledgerID != "" {
		params := map[string]string{"id": ledgerID}
		raw := apitest.FetchRawPost(t, c, ctx, "/0/private/QueryLedgers", params)
		resp, err := c.NewQueryLedgersService(ledgerID).Do(ctx)
		if err != nil {
			t.Fatalf("QueryLedgers: %v", err)
		}
		apitest.AssertCovers(t, "QueryLedgers", raw, resp)
		if _, ok := resp[ledgerID]; !ok {
			t.Errorf("QueryLedgers missing %s", ledgerID)
		}
		pace()
	} else {
		t.Log("QueryLedgers: no ledger entry to query; skipped")
	}

	// 13. Get Trade Volume.
	{
		params := map[string]string{"pair": "XBTUSD", "fee_schedule": "true"}
		raw := apitest.FetchRawPost(t, c, ctx, "/0/private/TradeVolume", params)
		resp, err := c.NewGetTradeVolumeService().SetPair("XBTUSD").SetFeeSchedule(true).Do(ctx)
		if err != nil {
			t.Fatalf("TradeVolume: %v", err)
		}
		apitest.AssertCovers(t, "TradeVolume", raw, resp)
		if len(resp.Schedules) == 0 {
			t.Errorf("TradeVolume returned no fee schedules with fee_schedule=true")
		} else if sch := resp.Schedules[0]; sch.Pair == "" || len(sch.Tiers) == 0 {
			t.Errorf("TradeVolume fee schedule invalid: %+v", sch)
		}
		pace()
	}

	// 14-17. Export report lifecycle: Add -> Status -> Retrieve -> Remove.
	testExportLifecycle(t, c, ctx)
}

func testExportLifecycle(t *testing.T, c *Client, ctx context.Context) {
	// 14. Request Export Report.
	ref, err := c.NewRequestExportReportService(ReportTypeTrades, "gokraken_test").Do(ctx)
	if err != nil {
		if apitest.Tolerable(t, "AddExport", err, "Permission denied", "permission") {
			return
		}
		t.Fatalf("AddExport: %v", err)
	}
	if ref.ID == "" {
		t.Fatal("AddExport returned empty id")
	}
	t.Logf("AddExport: id=%s", ref.ID)
	pace()

	// 15. Get Export Report Status (cover the report object fields).
	raw := apitest.FetchRawPost(t, c, ctx, "/0/private/ExportStatus", map[string]string{"report": "trades"})
	reports, err := c.NewGetExportReportStatusService(ReportTypeTrades).Do(ctx)
	if err != nil {
		t.Fatalf("ExportStatus: %v", err)
	}
	apitest.AssertCovers(t, "ExportStatus", raw, reports)

	// Find our report and wait briefly for it to be Processed.
	var status string
	for attempt := 0; attempt < 5; attempt++ {
		reports, err = c.NewGetExportReportStatusService(ReportTypeTrades).Do(ctx)
		if err != nil {
			t.Fatalf("ExportStatus poll: %v", err)
		}
		for _, r := range reports {
			if r.ID == ref.ID {
				status = r.Status
			}
		}
		if status == "Processed" {
			break
		}
		time.Sleep(2 * time.Second)
	}
	t.Logf("ExportStatus: report %s status=%s", ref.ID, status)

	// 16. Retrieve Data Export (binary ZIP) once processed.
	if status == "Processed" {
		data, err := c.NewRetrieveDataExportService(ref.ID).Do(ctx)
		if err != nil {
			t.Fatalf("RetrieveExport: %v", err)
		}
		if !bytes.HasPrefix(data, []byte("PK")) {
			t.Errorf("RetrieveExport: expected a ZIP archive, got %d bytes prefix %q", len(data), firstBytes(data, 8))
		} else {
			t.Logf("RetrieveExport: OK, %d-byte ZIP", len(data))
		}
		pace()
	} else {
		t.Logf("RetrieveExport: report not processed yet; skipped")
	}

	// 17. Delete Export Report (delete if processed, else cancel).
	opType := DeleteExportReportTypeDelete
	if status != "Processed" {
		opType = DeleteExportReportTypeCancel
	}
	del, err := c.NewDeleteExportReportService(ref.ID, opType).Do(ctx)
	if err != nil {
		t.Fatalf("RemoveExport: %v", err)
	}
	if !del.Delete && !del.Cancel {
		t.Errorf("RemoveExport: neither delete nor cancel succeeded: %+v", del)
	}
	t.Logf("RemoveExport: %+v", del)
}

func firstBytes(b []byte, n int) []byte {
	if len(b) < n {
		return b
	}
	return b[:n]
}

// TestTradeBalanceUnifiedDecode verifies TradeBalance decodes both unified
// account margin fields (2026-11-30) and standard non-unified responses.
func TestTradeBalanceUnifiedDecode(t *testing.T) {
	unifiedRaw := []byte(`{
		"eb": "13046.2541",
		"tb": "13046.2541",
		"m": "940.6739",
		"uv": "0.0000",
		"n": "0.0000",
		"c": "0.0000",
		"v": "0.0000",
		"e": "9963.0586",
		"mf": "9022.3847",
		"mfo": "9022.3847",
		"ml": "1059.14",
		"cl": "2962.6955",
		"upl": "-120.5000",
		"lmr": "396.2696",
		"lml": "2514.21",
		"lmr_by_product": {
			"spot_margin": "0.0000",
			"credit_line": "296.2696",
			"flexline": "0.0000",
			"derivatives": "100.0000"
		}
	}`)
	var tb TradeBalance
	if err := common.JSONUnmarshal(unifiedRaw, &tb); err != nil {
		t.Fatalf("unmarshal unified TradeBalance: %v", err)
	}
	apitest.AssertCovers(t, "TradeBalance(unified)", unifiedRaw, &tb)
	if !tb.CreditLiability.Equal(decimal.RequireFromString("2962.6955")) {
		t.Errorf("CreditLiability = %s, want 2962.6955", tb.CreditLiability)
	}
	if !tb.UnifiedUnrealizedPnL.Equal(decimal.RequireFromString("-120.5000")) {
		t.Errorf("UnifiedUnrealizedPnL = %s, want -120.5000", tb.UnifiedUnrealizedPnL)
	}
	if !tb.LiquidationMarginRequirement.Equal(decimal.RequireFromString("396.2696")) {
		t.Errorf("LiquidationMarginRequirement = %s, want 396.2696", tb.LiquidationMarginRequirement)
	}
	if !tb.LiquidationMarginLevel.Equal(decimal.RequireFromString("2514.21")) {
		t.Errorf("LiquidationMarginLevel = %s, want 2514.21", tb.LiquidationMarginLevel)
	}
	if tb.LiquidationMarginByProduct == nil {
		t.Fatal("LiquidationMarginByProduct is nil")
	}
	if !tb.LiquidationMarginByProduct.CreditLine.Equal(decimal.RequireFromString("296.2696")) ||
		!tb.LiquidationMarginByProduct.Derivatives.Equal(decimal.RequireFromString("100.0000")) {
		t.Errorf("LiquidationMarginByProduct = %+v", tb.LiquidationMarginByProduct)
	}

	stdRaw := []byte(`{
		"eb": "1101.3425",
		"tb": "392.2264",
		"m": "7.0354",
		"uv": "0.0000",
		"n": "-10.0232",
		"c": "21.1063",
		"v": "31.1297",
		"e": "382.2032",
		"mf": "375.1678",
		"mfo": "375.1678",
		"ml": "5432.57"
	}`)
	var std TradeBalance
	if err := common.JSONUnmarshal(stdRaw, &std); err != nil {
		t.Fatalf("unmarshal standard TradeBalance: %v", err)
	}
	apitest.AssertCovers(t, "TradeBalance(standard)", stdRaw, &std)
	if std.LiquidationMarginByProduct != nil {
		t.Errorf("standard TradeBalance unexpectedly populated LiquidationMarginByProduct: %+v", std.LiquidationMarginByProduct)
	}
}

// TestOrderInfoStrategyDecode verifies OrderInfo covers strategy_id and
// strategy_type (2026-12-01) and checks the Balance assetVersion and
// OpenOrders aclass setters.
func TestOrderInfoStrategyDecode(t *testing.T) {
	raw := []byte(`{
		"refid": null,
		"userref": 0,
		"status": "closed",
		"opentm": 1733011200.1234,
		"closetm": 1733011201.5678,
		"starttm": 0,
		"expiretm": 0,
		"descr": {
			"pair": "XBTUSD",
			"type": "buy",
			"ordertype": "limit",
			"price": "95000.0",
			"price2": "0",
			"leverage": "none",
			"order": "buy 0.01 XBTUSD @ limit 95000.0",
			"close": ""
		},
		"vol": "0.01000000",
		"vol_exec": "0.01000000",
		"cost": "950.00000",
		"fee": "0.95000",
		"price": "95000.0",
		"stopprice": "0.00000",
		"limitprice": "0.00000",
		"misc": "",
		"oflags": "fciq",
		"strategy_id": "AS1234-56789-ABCDEF",
		"strategy_type": "twap"
	}`)
	var info OrderInfo
	if err := common.JSONUnmarshal(raw, &info); err != nil {
		t.Fatalf("unmarshal strategy OrderInfo: %v", err)
	}
	apitest.AssertCovers(t, "OrderInfo(strategy)", raw, &info)
	if info.StrategyID != "AS1234-56789-ABCDEF" {
		t.Errorf("StrategyID = %q, want AS1234-56789-ABCDEF", info.StrategyID)
	}
	if info.StrategyType != StrategyTypeTWAP {
		t.Errorf("StrategyType = %q, want %q", info.StrategyType, StrategyTypeTWAP)
	}

	c := NewClient()
	bal := c.NewGetAccountBalanceService().SetAssetVersion(1)
	if got := bal.params["assetVersion"]; got != "1" {
		t.Errorf("Balance assetVersion = %q, want 1", got)
	}
	oo := c.NewGetOpenOrdersService().SetAssetClass("tokenized_asset")
	if got := oo.params["aclass"]; got != "tokenized_asset" {
		t.Errorf("OpenOrders aclass = %q, want tokenized_asset", got)
	}
}

// TestOrderInfoGroupDecode verifies OrderInfo covers group_id, group_type and
// group_role, as well as the newly documented misc/oflags values (2026-12-10).
func TestOrderInfoGroupDecode(t *testing.T) {
	raw := []byte(`{
		"refid": null,
		"userref": 0,
		"status": "open",
		"opentm": 1733800000.5,
		"starttm": 0,
		"expiretm": 0,
		"descr": {
			"pair": "XBTUSD",
			"type": "buy",
			"ordertype": "limit",
			"price": "95000.0",
			"price2": "0",
			"leverage": "none",
			"order": "buy 0.01 XBTUSD @ limit 95000.0",
			"close": ""
		},
		"vol": "0.01000000",
		"vol_exec": "0.00000000",
		"cost": "0.00000",
		"fee": "0.00000",
		"price": "0.0",
		"stopprice": "0.00000",
		"limitprice": "0.00000",
		"misc": "creditliquidated",
		"oflags": "fciq,iceberg,triggered_by_automation,instant-settle,ipo",
		"group_id": "OG1234-56789-ABCDEF",
		"group_type": "bracket",
		"group_role": "primary"
	}`)
	var info OrderInfo
	if err := common.JSONUnmarshal(raw, &info); err != nil {
		t.Fatalf("unmarshal grouped OrderInfo: %v", err)
	}
	apitest.AssertCovers(t, "OrderInfo(group)", raw, &info)
	if info.GroupID != "OG1234-56789-ABCDEF" {
		t.Errorf("GroupID = %q, want OG1234-56789-ABCDEF", info.GroupID)
	}
	if info.GroupType != OrderGroupTypeBracket {
		t.Errorf("GroupType = %q, want %q", info.GroupType, OrderGroupTypeBracket)
	}
	if info.GroupRole != OrderGroupRolePrimary {
		t.Errorf("GroupRole = %q, want %q", info.GroupRole, OrderGroupRolePrimary)
	}
	if info.Misc != "creditliquidated" {
		t.Errorf("Misc = %q, want creditliquidated", info.Misc)
	}
	if info.OrderFlags != "fciq,iceberg,triggered_by_automation,instant-settle,ipo" {
		t.Errorf("OrderFlags = %q", info.OrderFlags)
	}
}
