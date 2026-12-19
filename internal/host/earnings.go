package host

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// P2Pool has no pool balance: every time the pool finds a Monero block, each
// miner's share is paid straight to their wallet inside that block. P2Pool logs
// one line per payout to the wallet it mines for:
//
//	NOTICE  2026-12-19 06:30:00.1234 P2Pool Your wallet 4... got a payout of 0.000612345678 XMR in block 3830500
//
// (times are UTC). Averion keeps those lines in a small ledger so the
// dashboard can show what has been paid, even after P2Pool's log is gone.

var (
	payoutRe  = regexp.MustCompile(`Your wallet (\S+) got a payout of (\d+)\.(\d{12}) XMR in block (\d+)`)
	logTimeRe = regexp.MustCompile(`(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2})`)
)

// Payout is one payment P2Pool made to a wallet.
type Payout struct {
	Height uint64    `json:"height"`
	Atomic uint64    `json:"atomic"` // 1 XMR = 10^12
	Wallet string    `json:"wallet"`
	Time   time.Time `json:"time"`
}

// ParsePayout reads a P2Pool payout line. now is used when the line has no time.
func ParsePayout(line string, now time.Time) (Payout, bool) {
	m := payoutRe.FindStringSubmatch(line)
	if m == nil {
		return Payout{}, false
	}
	whole, err1 := strconv.ParseUint(m[2], 10, 64)
	frac, err2 := strconv.ParseUint(m[3], 10, 64)
	height, err3 := strconv.ParseUint(m[4], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || whole > 18_000_000 {
		return Payout{}, false
	}
	p := Payout{Height: height, Atomic: whole*1_000_000_000_000 + frac, Wallet: m[1], Time: now}
	if t := logTimeRe.FindStringSubmatch(line); t != nil {
		if ts, err := time.Parse("2006-01-02 15:04:05", t[1]); err == nil {
			p.Time = ts.UTC()
		}
	}
	return p, true
}

// Ledger is the payouts seen so far, saved in payouts.json.
type Ledger struct {
	path string
	mu   sync.Mutex
	list []Payout
}

const maxLedger = 20000

func openLedger(path string) *Ledger {
	l := &Ledger{path: path}
	if b, err := os.ReadFile(path); err == nil && len(b) < 16<<20 {
		json.Unmarshal(b, &l.list)
	}
	return l
}

// Add records a payout once (P2Pool can report the same block again after a
// restart) and saves the ledger. It reports whether the payout was new.
func (l *Ledger) Add(p Payout) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.addLocked(p) {
		return false
	}
	l.saveLocked()
	return true
}

func (l *Ledger) addLocked(p Payout) bool {
	for _, q := range l.list {
		if q.Height == p.Height && q.Wallet == p.Wallet {
			return false
		}
	}
	l.list = append(l.list, p)
	sort.Slice(l.list, func(i, j int) bool { return l.list[i].Height < l.list[j].Height })
	if len(l.list) > maxLedger {
		l.list = l.list[len(l.list)-maxLedger:]
	}
	return true
}

func (l *Ledger) saveLocked() {
	b, err := json.MarshalIndent(l.list, "", " ")
	if err != nil {
		return
	}
	tmp := l.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, l.path)
	}
}

// For returns the payouts to one wallet, oldest first.
func (l *Ledger) For(wallet string) []Payout {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []Payout
	for _, p := range l.list {
		if p.Wallet == wallet {
			out = append(out, p)
		}
	}
	return out
}

// ScanLog adds the payouts in a P2Pool log file, so payouts from before
// Averion kept a ledger (or while it wasn't watching) are counted too.
func (l *Ledger) ScanLog(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	n := 0
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if !strings.Contains(line, "got a payout of") {
			continue
		}
		if p, ok := ParsePayout(line, time.Now().UTC()); ok {
			l.mu.Lock()
			if l.addLocked(p) {
				n++
			}
			l.mu.Unlock()
		}
	}
	if n > 0 {
		l.mu.Lock()
		l.saveLocked()
		l.mu.Unlock()
	}
	return n
}

// xmrString formats atomic units as XMR with all 12 decimals.
func xmrString(a uint64) string {
	return strconv.FormatUint(a/1_000_000_000_000, 10) + "." + fmt12(a%1_000_000_000_000)
}

func fmt12(v uint64) string {
	s := strconv.FormatUint(v, 10)
	return strings.Repeat("0", 12-len(s)) + s
}

// Earnings is what the dashboard shows about money.
type Earnings struct {
	Wallet        string   `json:"wallet"`
	TotalAtomic   uint64   `json:"total_atomic"`
	Payouts       int      `json:"payouts"`
	Last24hAtomic uint64   `json:"last_24h_atomic"`
	Last          *Payout  `json:"last,omitempty"`
	Recent        []Payout `json:"recent,omitempty"` // newest first, up to 10

	// Estimates; zero when P2Pool hasn't reported yet.
	SharePercent    float64 `json:"share_percent"`     // your share of the next block P2Pool finds
	NextBlockAtomic uint64  `json:"next_block_atomic"` // that share in XMR at the current block reward
	PerDayAtomic    uint64  `json:"per_day_atomic"`    // long-run average at the current hashrate
	PoolBlockEveryS float64 `json:"pool_block_every_s"`
	PoolLastBlock   int64   `json:"pool_last_block_time"` // unix seconds, 0 if none yet
	RewardAtomic    uint64  `json:"reward_atomic"`
}

// poolAPI reads one of P2Pool's data-API files if it is fresh.
func poolAPI(dir, name string, v any) bool {
	p := filepath.Join(dir, "p2pool", "api", filepath.FromSlash(name))
	st, err := os.Stat(p)
	if err != nil || time.Since(st.ModTime()) > 10*time.Minute || st.Size() > 1<<20 {
		return false
	}
	b, err := os.ReadFile(p)
	return err == nil && json.Unmarshal(b, v) == nil
}

// earnings builds the money summary. hashrate is the whole fleet's H/s.
func earnings(l *Ledger, dir, wallet string, hashrate float64, running bool, now time.Time) Earnings {
	e := Earnings{Wallet: wallet}
	list := l.For(wallet)
	for _, p := range list {
		e.TotalAtomic += p.Atomic
		if now.Sub(p.Time) < 24*time.Hour {
			e.Last24hAtomic += p.Atomic
		}
	}
	e.Payouts = len(list)
	if n := len(list); n > 0 {
		last := list[n-1]
		e.Last = &last
		for i := n - 1; i >= 0 && len(e.Recent) < 10; i-- {
			e.Recent = append(e.Recent, list[i])
		}
	}
	if !running {
		return e
	}
	var net struct {
		Difficulty float64 `json:"difficulty"`
		Reward     uint64  `json:"reward"`
	}
	var local struct {
		Share    float64 `json:"block_reward_share_percent"`
		Hashrate float64 `json:"hashrate_15m"`
	}
	var pool struct {
		S struct {
			HashRate      float64 `json:"hashRate"`
			LastBlockTime int64   `json:"lastBlockFoundTime"`
		} `json:"pool_statistics"`
	}
	haveNet := poolAPI(dir, "network/stats", &net) && net.Difficulty > 0
	if poolAPI(dir, "local/stratum", &local) {
		e.SharePercent = local.Share
		if hashrate <= 0 {
			hashrate = local.Hashrate
		}
	}
	if haveNet {
		e.RewardAtomic = net.Reward
		e.NextBlockAtomic = uint64(e.SharePercent / 100 * float64(net.Reward))
		// Over time you earn your fraction of the whole network's hashrate
		// times every block reward: hashrate / (difficulty / 120 s) * 720 blocks/day.
		if hashrate > 0 {
			e.PerDayAtomic = uint64(hashrate * 86400 / net.Difficulty * float64(net.Reward))
		}
	}
	if poolAPI(dir, "pool/stats", &pool) {
		e.PoolLastBlock = pool.S.LastBlockTime
		if haveNet && pool.S.HashRate > 0 {
			e.PoolBlockEveryS = net.Difficulty / pool.S.HashRate
		}
	}
	return e
}

// migrateP2PoolFiles moves P2Pool's own files into its folder. Earlier
// versions gave P2Pool its data folder without a trailing separator, and P2Pool
// adds file names straight onto it, so its log, cache and peer list landed next
// to the folder as "p2poolp2pool.log" and so on.
func migrateP2PoolFiles(dir string) {
	pdata := filepath.Join(dir, "p2pool")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, "p2poolp2pool") {
			continue
		}
		dst := filepath.Join(pdata, strings.TrimPrefix(name, "p2pool"))
		if _, err := os.Stat(dst); err == nil {
			continue // keep the newer one
		}
		os.MkdirAll(pdata, 0o755)
		os.Rename(filepath.Join(dir, name), dst)
	}
}
