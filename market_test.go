package kraken

import (
	"strings"
	"testing"

	"github.com/UnipayFI/go-kraken/internal/apitest"
)

// TestMarketData exercises every public market-data endpoint against the live
// Kraken API and verifies the typed structs cover every field the API returns.
func TestMarketData(t *testing.T) {
	c := NewClient(apitest.PublicOptions()...)
	ctx := apitest.Ctx(t)

	// 1. Get Server Time.
	{
		raw := apitest.FetchRawGet(t, c, ctx, "/0/public/Time", nil)
		resp, err := c.NewGetServerTimeService().Do(ctx)
		if err != nil {
			t.Fatalf("ServerTime: %v", err)
		}
		apitest.AssertCovers(t, "ServerTime", raw, resp)
		if resp.UnixTime.IsZero() {
			t.Error("ServerTime.UnixTime is zero")
		}
	}

	// 2. Get System Status.
	{
		raw := apitest.FetchRawGet(t, c, ctx, "/0/public/SystemStatus", nil)
		resp, err := c.NewGetSystemStatusService().Do(ctx)
		if err != nil {
			t.Fatalf("SystemStatus: %v", err)
		}
		apitest.AssertCovers(t, "SystemStatus", raw, resp)
		if resp.Status == "" {
			t.Error("SystemStatus.Status is empty")
		}
	}

	// 3. Get Asset Info.
	{
		params := map[string]string{"asset": "XBT,ETH,USDT"}
		raw := apitest.FetchRawGet(t, c, ctx, "/0/public/Assets", params)
		resp, err := c.NewGetAssetInfoService().SetAsset("XBT", "ETH", "USDT").Do(ctx)
		if err != nil {
			t.Fatalf("Assets: %v", err)
		}
		apitest.AssertCovers(t, "Assets", raw, resp)
		if len(resp) == 0 {
			t.Error("Assets returned no assets")
		}
	}
	{
		// include_spv=false on tokenized_asset full listing omits SPV entries (2026-11-26).
		params := map[string]string{"aclass": "tokenized_asset", "include_spv": "false"}
		raw := apitest.FetchRawGet(t, c, ctx, "/0/public/Assets", params)
		resp, err := c.NewGetAssetInfoService().SetAssetClass("tokenized_asset").SetIncludeSPV(false).Do(ctx)
		if err != nil {
			t.Fatalf("Assets(tokenized_asset, include_spv=false): %v", err)
		}
		apitest.AssertCovers(t, "Assets(tokenized_asset)", raw, resp)
		if len(resp) == 0 {
			t.Error("Assets(tokenized_asset, include_spv=false) returned no assets")
		}
		for k := range resp {
			if strings.HasSuffix(k, "SPV") {
				t.Errorf("Assets(include_spv=false) unexpectedly returned SPV asset %q", k)
				break
			}
		}
	}
	{
		// Filtering by SPV + rebased x names returns both entries separately (2026-12-08).
		params := map[string]string{"aclass": "tokenized_asset", "asset": "AAPLSPV,AAPLx"}
		raw := apitest.FetchRawGet(t, c, ctx, "/0/public/Assets", params)
		resp, err := c.NewGetAssetInfoService().SetAssetClass("tokenized_asset").SetAsset("AAPLSPV", "AAPLx").Do(ctx)
		if err != nil {
			t.Fatalf("Assets(AAPLSPV,AAPLx): %v", err)
		}
		apitest.AssertCovers(t, "Assets(AAPLSPV,AAPLx)", raw, resp)
		spv, ok := resp["AAPLSPV"]
		if !ok || spv.AltName != "AAPLSPV" || !spv.TokenMultiplier.IsZero() {
			t.Errorf("Assets AAPLSPV = %+v (ok=%v), want altname=AAPLSPV and zero token_multiplier", spv, ok)
		}
		x, ok := resp["AAPLx"]
		if !ok || x.AltName != "AAPLx" || x.TokenMultiplier.IsZero() {
			t.Errorf("Assets AAPLx = %+v (ok=%v), want altname=AAPLx and non-zero token_multiplier", x, ok)
		}
	}

	// 4. Get Tradable Asset Pairs (all pairs, to surface optional fields).
	{
		raw := apitest.FetchRawGet(t, c, ctx, "/0/public/AssetPairs", nil)
		resp, err := c.NewGetTradableAssetPairsService().Do(ctx)
		if err != nil {
			t.Fatalf("AssetPairs: %v", err)
		}
		apitest.AssertCovers(t, "AssetPairs", raw, resp)
		if p, ok := resp["XXBTZUSD"]; !ok || p.AltName != "XBTUSD" {
			t.Errorf("AssetPairs missing/incorrect XXBTZUSD: %+v", p)
		}
	}
	{
		// include_spv=false on tokenized_asset full listing omits SPV pair entries (2026-11-26).
		params := map[string]string{"aclass_base": "tokenized_asset", "include_spv": "false"}
		raw := apitest.FetchRawGet(t, c, ctx, "/0/public/AssetPairs", params)
		resp, err := c.NewGetTradableAssetPairsService().SetAssetClassBase("tokenized_asset").SetIncludeSPV(false).Do(ctx)
		if err != nil {
			t.Fatalf("AssetPairs(tokenized_asset, include_spv=false): %v", err)
		}
		apitest.AssertCovers(t, "AssetPairs(tokenized_asset)", raw, resp)
		if len(resp) == 0 {
			t.Error("AssetPairs(tokenized_asset, include_spv=false) returned no pairs")
		}
		for k, p := range resp {
			if strings.HasSuffix(p.Base, "SPV") {
				t.Errorf("AssetPairs(include_spv=false) unexpectedly returned SPV pair %q (base=%q)", k, p.Base)
				break
			}
		}
	}
	{
		// Filtering by SPV + rebased x pair names returns both entries separately (2026-12-08).
		params := map[string]string{"aclass_base": "tokenized_asset", "pair": "AAPLSPVUSD,AAPLxUSD"}
		raw := apitest.FetchRawGet(t, c, ctx, "/0/public/AssetPairs", params)
		resp, err := c.NewGetTradableAssetPairsService().SetAssetClassBase("tokenized_asset").SetPair("AAPLSPVUSD", "AAPLxUSD").Do(ctx)
		if err != nil {
			t.Fatalf("AssetPairs(AAPLSPVUSD,AAPLxUSD): %v", err)
		}
		apitest.AssertCovers(t, "AssetPairs(AAPLSPVUSD,AAPLxUSD)", raw, resp)
		spv, ok := resp["AAPLSPVUSD"]
		if !ok || spv.AltName != "AAPLSPVUSD" || spv.WSName != "AAPLSPV/USD" || spv.Base != "AAPLSPV" {
			t.Errorf("AssetPairs AAPLSPVUSD = %+v (ok=%v), want SPV names", spv, ok)
		}
		x, ok := resp["AAPLxUSD"]
		if !ok || x.AltName != "AAPLxUSD" || x.WSName != "AAPLx/USD" || x.Base != "AAPLx" {
			t.Errorf("AssetPairs AAPLxUSD = %+v (ok=%v), want x names", x, ok)
		}
	}

	// 5. Get Ticker Information.
	{
		params := map[string]string{"pair": "XBTUSD,ETHUSD"}
		raw := apitest.FetchRawGet(t, c, ctx, "/0/public/Ticker", params)
		resp, err := c.NewGetTickerService().SetPair("XBTUSD", "ETHUSD").Do(ctx)
		if err != nil {
			t.Fatalf("Ticker: %v", err)
		}
		apitest.AssertCovers(t, "Ticker", raw, resp)
		if tk, ok := resp["XXBTZUSD"]; !ok || tk.Ask.Price.IsZero() {
			t.Errorf("Ticker missing/zero XXBTZUSD ask: %+v", tk)
		}
	}

	// 6. Get OHLC Data (tuple endpoint: verify columns decode + sanity).
	{
		resp, err := c.NewGetOHLCDataService("XBTUSD").SetInterval(Interval1h).Do(ctx)
		if err != nil {
			t.Fatalf("OHLC: %v", err)
		}
		if resp.Pair != "XXBTZUSD" {
			t.Errorf("OHLC pair = %q, want XXBTZUSD", resp.Pair)
		}
		if len(resp.Candles) == 0 {
			t.Fatal("OHLC returned no candles")
		}
		k := resp.Candles[0]
		if k.Time.IsZero() || k.Open.IsZero() || k.Close.IsZero() {
			t.Errorf("OHLC candle has zero fields: %+v", k)
		}
		if resp.Last.IsZero() {
			t.Error("OHLC.Last cursor is zero")
		}
	}

	// 7. Get Order Book.
	{
		params := map[string]string{"pair": "XBTUSD", "count": "10"}
		raw := apitest.FetchRawGet(t, c, ctx, "/0/public/Depth", params)
		resp, err := c.NewGetOrderBookService("XBTUSD").SetCount(10).Do(ctx)
		if err != nil {
			t.Fatalf("Depth: %v", err)
		}
		// Rebuild the pair-keyed shape Kraken returns for coverage.
		typed := map[string]OrderBook{resp.Pair: {Asks: resp.Asks, Bids: resp.Bids}}
		apitest.AssertCovers(t, "Depth", raw, typed)
		if len(resp.Asks) == 0 || len(resp.Bids) == 0 {
			t.Fatal("Depth returned empty asks/bids")
		}
		if resp.Asks[0].Price.IsZero() || resp.Asks[0].Timestamp.IsZero() {
			t.Errorf("Depth ask entry has zero fields: %+v", resp.Asks[0])
		}
	}

	// 8. Get Recent Trades (tuple endpoint).
	{
		resp, err := c.NewGetRecentTradesService("XBTUSD").SetCount(10).Do(ctx)
		if err != nil {
			t.Fatalf("Trades: %v", err)
		}
		if resp.Pair != "XXBTZUSD" || len(resp.Trades) == 0 {
			t.Fatalf("Trades pair=%q count=%d", resp.Pair, len(resp.Trades))
		}
		tr := resp.Trades[0]
		if tr.Price.IsZero() || tr.Time.IsZero() || (tr.Side != "b" && tr.Side != "s") {
			t.Errorf("Trade has bad fields: %+v", tr)
		}
		if resp.Last == "" {
			t.Error("Trades.Last cursor is empty")
		}
	}

	// 9. Get Recent Spreads (tuple endpoint).
	{
		resp, err := c.NewGetRecentSpreadsService("XBTUSD").Do(ctx)
		if err != nil {
			t.Fatalf("Spread: %v", err)
		}
		if resp.Pair != "XXBTZUSD" || len(resp.Spreads) == 0 {
			t.Fatalf("Spread pair=%q count=%d", resp.Pair, len(resp.Spreads))
		}
		sp := resp.Spreads[0]
		if sp.Time.IsZero() || sp.Bid.IsZero() || sp.Ask.IsZero() {
			t.Errorf("Spread has zero fields: %+v", sp)
		}
	}

	// 10. Get Grouped Order Book.
	{
		params := map[string]string{"pair": "XBTUSD", "depth": "10", "grouping": "10"}
		raw := apitest.FetchRawGet(t, c, ctx, "/0/public/GroupedBook", params)
		resp, err := c.NewGetGroupedOrderBookService("XBTUSD").SetDepth(10).SetGrouping(10).Do(ctx)
		if err != nil {
			t.Fatalf("GroupedBook: %v", err)
		}
		apitest.AssertCovers(t, "GroupedBook", raw, resp)
		if len(resp.Asks) == 0 || resp.Asks[0].Price.IsZero() {
			t.Errorf("GroupedBook empty/zero asks: %+v", resp)
		}
	}

	// 12. Get Maintenance Schedule (events is absent when nothing is scheduled).
	{
		raw := apitest.FetchRawGet(t, c, ctx, "/0/public/MaintenanceSchedule", nil)
		resp, err := c.NewGetMaintenanceScheduleService().Do(ctx)
		if err != nil {
			t.Fatalf("MaintenanceSchedule: %v", err)
		}
		apitest.AssertCovers(t, "MaintenanceSchedule", raw, resp)
		for _, ev := range resp.Events {
			if ev.EventID == 0 || ev.ExpectedStartUTC.IsZero() || ev.Title == "" {
				t.Errorf("MaintenanceSchedule event has zero fields: %+v", ev)
			}
		}
	}

	// 13. Get Instrument Definitions (PUT /0/public/InstrumentDefinitions).
	{
		raw := apitest.FetchRawPutJSON(t, c, ctx, "/0/public/InstrumentDefinitions", map[string]any{})
		resp, err := c.NewGetInstrumentDefinitionsService().Do(ctx)
		if err != nil {
			t.Fatalf("InstrumentDefinitions: %v", err)
		}
		apitest.AssertCovers(t, "InstrumentDefinitions", raw, resp)
		if len(resp.InstrumentDefinitions) == 0 {
			t.Fatal("InstrumentDefinitions returned no instruments")
		}
		first := resp.InstrumentDefinitions[0]
		if first.InstrumentID == "" || first.Symbol == "" || first.ProductType == "" || first.QuoteAsset.Symbol == "" {
			t.Errorf("InstrumentDefinition missing required fields: %+v", first)
		}
		if first.ProductType == "future" && (first.Future == nil || first.Future.ContractSize.IsZero() || first.Future.TickSize.IsZero()) {
			t.Errorf("InstrumentDefinition future block missing/zero: %+v", first.Future)
		}
		if first.Future != nil && !first.Future.MinimumTradableContracts.IsZero() && !first.Future.MinimumTradableShares.IsZero() {
			want := first.Future.MinimumTradableContracts.Mul(first.Future.ContractSize)
			if !first.Future.MinimumTradableShares.Equal(want) {
				t.Errorf("InstrumentDefinition minimum_tradable_shares = %s, want %s (%s * %s)",
					first.Future.MinimumTradableShares, want, first.Future.MinimumTradableContracts, first.Future.ContractSize)
			}
		}

		// Cursor pagination: fetch two small pages and verify they don't overlap.
		pagedRaw := apitest.FetchRawPutJSON(t, c, ctx, "/0/public/InstrumentDefinitions", map[string]any{"limit": 2})
		page, err := c.NewGetInstrumentDefinitionsService().SetLimit(2).Do(ctx)
		if err != nil {
			t.Fatalf("InstrumentDefinitions(limit=2): %v", err)
		}
		apitest.AssertCovers(t, "InstrumentDefinitions(paged)", pagedRaw, page)
		if page.Cursor.Next != "" {
			next, err := c.NewGetInstrumentDefinitionsService().SetLimit(2).SetCursor(page.Cursor.Next).Do(ctx)
			if err != nil {
				t.Fatalf("InstrumentDefinitions(cursor): %v", err)
			}
			seen := map[string]bool{}
			for _, d := range page.InstrumentDefinitions {
				seen[d.InstrumentID] = true
			}
			for _, d := range next.InstrumentDefinitions {
				if seen[d.InstrumentID] {
					t.Errorf("InstrumentDefinitions cursor page repeated instrument_id %q", d.InstrumentID)
				}
			}
		}

		// Filter by instrument_ids.
		filtered, err := c.NewGetInstrumentDefinitionsService().SetInstrumentIDs(first.InstrumentID).Do(ctx)
		if err != nil {
			t.Fatalf("InstrumentDefinitions(instrument_ids=%s): %v", first.InstrumentID, err)
		}
		if len(filtered.InstrumentDefinitions) != 1 || filtered.InstrumentDefinitions[0].InstrumentID != first.InstrumentID {
			t.Errorf("InstrumentDefinitions(instrument_ids=%s) = %+v", first.InstrumentID, filtered.InstrumentDefinitions)
		}
	}
}
