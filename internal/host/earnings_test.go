package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mday440/averion-p2pool/internal/config"
)

const testWallet = "44AFFq5kSiGBoZ4NMDwYtN18obc8AemS33DBLWs3H7otXft3XjrpDtQGv7SqSsaBYBb98uNbr2VBBEt7f2wfn3RVGQBEP3A"

// The exact text P2Pool v4.18.1 prints (src/side_chain.cpp and src/p2pool.cpp),
// as it appears in p2pool.log and on its console without colors.
const payoutLine = "NOTICE  2026-12-19 06:30:05.1234 P2Pool Your wallet " + testWallet + " got a payout of 0.000612345678 XMR in block 3830500"

func TestParsePayout(t *testing.T) {
	p, ok := ParsePayout(payoutLine, time.Time{})
	if !ok {
		t.Fatal("not parsed")
	}
	if p.Atomic != 612345678 || p.Height != 3830500 || p.Wallet != testWallet {
		t.Fatalf("got %+v", p)
	}
	if want := time.Date(2026, 12, 19, 6, 30, 5, 0, time.UTC); !p.Time.Equal(want) {
		t.Fatalf("time %v, want %v", p.Time, want)
	}
	big, ok := ParsePayout("Your wallet X got a payout of 12.000000000001 XMR in block 7", time.Unix(5, 0))
	if !ok || big.Atomic != 12_000_000_000_001 || !big.Time.Equal(time.Unix(5, 0)) {
		t.Fatalf("got %+v", big)
	}
	for _, l := range []string{
		"Your wallet X didn't get a payout in block 5 because you had no shares in PPLNS window",
		"Your wallet X got a payout of 0.5 XMR in block 5", // not P2Pool's 12-decimal format
		"BLOCK FOUND: main chain block at height 5 was mined by you",
	} {
		if _, ok := ParsePayout(l, time.Now()); ok {
			t.Errorf("parsed %q", l)
		}
	}
	if xmrString(612345678) != "0.000612345678" || xmrString(12_000_000_000_001) != "12.000000000001" {
		t.Fatal("xmrString")
	}
}

func TestLedgerDedupesAndPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "payouts.json")
	l := openLedger(path)
	p, _ := ParsePayout(payoutLine, time.Now())
	if !l.Add(p) || l.Add(p) {
		t.Fatal("the same block must count once")
	}
	other := p
	other.Height++
	l.Add(other)
	again := openLedger(path)
	if got := again.For(testWallet); len(got) != 2 || got[0].Height != 3830500 {
		t.Fatalf("after reopening: %+v", got)
	}
	if len(again.For("someone-else")) != 0 {
		t.Fatal("other wallets must not count")
	}
}

func TestScanLogCountsPastPayouts(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "p2pool.log")
	content := strings.Join([]string{
		"NOTICE  2026-12-18 01:00:00.0000 P2Pool BLOCK FOUND: main chain block at height 3830400 was mined by someone else in this p2pool",
		strings.Replace(payoutLine, "3830500", "3830400", 1),
		"NOTICE  2026-12-18 02:00:00.0000 P2Pool Your wallet " + testWallet + " didn't get a payout in block 3830450 because you had no shares in PPLNS window",
		payoutLine,
		payoutLine, // P2Pool can repeat a payout after a restart
	}, "\n")
	os.WriteFile(log, []byte(content), 0o600)
	l := openLedger(filepath.Join(dir, "payouts.json"))
	if n := l.ScanLog(log); n != 2 {
		t.Fatalf("found %d new payouts, want 2", n)
	}
	if n := l.ScanLog(log); n != 0 {
		t.Fatalf("second scan found %d, want 0", n)
	}
	if _, err := os.Stat(filepath.Join(dir, "payouts.json")); err != nil {
		t.Fatal("ledger not saved after scan")
	}
}

func writeAPI(t *testing.T, dir, name, body string) {
	p := filepath.Join(dir, "p2pool", "api", filepath.FromSlash(name))
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestEarningsEstimates(t *testing.T) {
	dir := t.TempDir()
	l := openLedger(filepath.Join(dir, "payouts.json"))
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	l.Add(Payout{Height: 1, Atomic: 1_000_000_000, Wallet: testWallet, Time: now.Add(-48 * time.Hour)})
	l.Add(Payout{Height: 2, Atomic: 2_000_000_000, Wallet: testWallet, Time: now.Add(-time.Hour)})
	l.Add(Payout{Height: 3, Atomic: 9_000_000_000, Wallet: "other", Time: now})

	// Field names and formats as P2Pool v4.18.1 writes them (src/p2pool.cpp,
	// src/stratum_server.cpp).
	writeAPI(t, dir, "network/stats", `{"difficulty":480000000000,"hash":"ab","height":3830500,"reward":600000000000,"timestamp":1797600000}`)
	writeAPI(t, dir, "local/stratum", `{"hashrate_15m":3900,"block_reward_share_percent":0.25,"wallet":"`+testWallet+`","workers":[]}`)
	writeAPI(t, dir, "pool/stats", `{"pool_list":["pplns"],"pool_statistics":{"hashRate":40000000,"miners":900,"lastBlockFoundTime":1797590000,"totalBlocksFound":3}}`)

	e := earnings(l, dir, testWallet, 4000, true, now)
	if e.TotalAtomic != 3_000_000_000 || e.Payouts != 2 || e.Last24hAtomic != 2_000_000_000 {
		t.Fatalf("totals: %+v", e)
	}
	if e.Last == nil || e.Last.Height != 2 || len(e.Recent) != 2 || e.Recent[0].Height != 2 {
		t.Fatalf("last/recent: %+v", e)
	}
	// 0.25% of a 0.6 XMR reward.
	if e.NextBlockAtomic != 1_500_000_000 {
		t.Fatalf("next block %d", e.NextBlockAtomic)
	}
	// 4000 H/s * 86400 s / 480e9 * 0.6 XMR = 0.000432 XMR/day.
	if e.PerDayAtomic != 432_000_000 {
		t.Fatalf("per day %d", e.PerDayAtomic)
	}
	// 480e9 / 40e6 H/s = 12000 s between P2Pool blocks.
	if e.PoolBlockEveryS != 12000 || e.PoolLastBlock != 1797590000 {
		t.Fatalf("pool: %+v", e)
	}
	// Uses P2Pool's own hashrate when the fleet total isn't known.
	if e2 := earnings(l, dir, testWallet, 0, true, now); e2.PerDayAtomic != uint64(3900*86400/480e9*6e11) {
		t.Fatalf("fallback per day %d", e2.PerDayAtomic)
	}
	// Stopped: totals still shown, no estimates from stale files.
	if e3 := earnings(l, dir, testWallet, 4000, false, now); e3.TotalAtomic != 3_000_000_000 || e3.PerDayAtomic != 0 || e3.NextBlockAtomic != 0 {
		t.Fatalf("stopped: %+v", e3)
	}
}

func TestMigrateP2PoolFiles(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"p2poolp2pool.log", "p2poolp2pool.cache", "p2poolp2pool_peers.txt", "payouts.json"} {
		os.WriteFile(filepath.Join(dir, n), []byte(n), 0o600)
	}
	migrateP2PoolFiles(dir)
	for _, n := range []string{"p2pool.log", "p2pool.cache", "p2pool_peers.txt"} {
		if b, err := os.ReadFile(filepath.Join(dir, "p2pool", n)); err != nil || string(b) != "p2pool"+n {
			t.Errorf("%s not moved: %v", n, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "payouts.json")); err != nil {
		t.Error("unrelated file moved")
	}
}

func TestP2PoolDataDirEndsWithSeparator(t *testing.T) {
	args := P2PoolArgs(config.Defaults().Host, "127.0.0.1", 18081, 18083, filepath.Join("x", "p2pool"))
	for i, a := range args {
		if a == "--data-dir" {
			if !strings.HasSuffix(args[i+1], string(filepath.Separator)) {
				t.Fatalf("data dir %q: P2Pool would write p2poolp2pool.log beside the folder", args[i+1])
			}
			return
		}
	}
	t.Fatal("no --data-dir")
}
