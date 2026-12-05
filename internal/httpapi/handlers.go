package httpapi

import (
	"bytes"
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/query"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/schema"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/seo"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/store"
	appver "github.com/yentencoin/Yenten-Explorer-Go/internal/version"
)

// pageData is the base template model.
type pageData struct {
	Title     string
	Version   string
	NoIndex   bool
	TipLine   string
	ModeNote  string
	Snapshot  bool
	Tip       *query.TipInfo
	Stats     *query.Stats
	Blocks    []query.BlockSummary
	Block     *query.BlockDetail
	Tx        *query.TxDetail
	Addr      *query.AddressDetail
	Entries   []query.RichEntry
	BlockTime string
	TxTime    string
	Page      int
	PrevURL   string
	NextURL   string
	Error     string
	Kind      string
	Value     string
	URL       string

	// presentation / derived (no extra DB reads)
	NetworkStatus     string
	StatusClass       string
	MinedSupply       string
	NextHalvingHeight int64
	HalvingPct        int
	DifficultySpark   template.HTML
	TxSpark           template.HTML
	TxFee             string
	TxFeeKnown        bool
	TxConfirmations   int64

	// challenge
	ChallengeID string
	Prompt      string
	TargetSVG   template.HTML
	Options     []challengeOption
}

type challengeOption struct {
	Index int
	Label string
	SVG   template.HTML
}

func (s *Server) tipLine() string {
	h, _ := s.q.Tip(nil)
	return fmt.Sprintf("height %d", h.Height)
}

func (s *Server) baseData(title string, noindex bool) *pageData {
	d := &pageData{Title: title, Version: appver.Version, NoIndex: noindex, Snapshot: s.snapshot}
	if t, err := s.q.Tip(nil); err == nil {
		d.Tip = t
		d.TipLine = fmt.Sprintf("height %d · mode %s", t.Height, modeName(t.Mode))
		if s.snapshot || t.Phase == "snapshot" {
			d.Snapshot = true
		}
		d.StatusClass = statusClass(t.Phase, t.Mode)
		d.NetworkStatus = statusLabel(t.Phase, t.Mode)
		if t.Height >= 0 {
			d.MinedSupply = fmtYTN(minedSupply(t.Height))
			d.NextHalvingHeight = nextHalvingHeight(t.Height)
			d.HalvingPct = halvingPct(t.Height)
		}
	}
	return d
}

func modeName(m string) string {
	switch m {
	case "archive":
		return "archive import"
	case "p2p":
		return "P2P live"
	case "rpc":
		return "RPC"
	}
	if m == "" {
		return "starting"
	}
	return m
}

func (s *Server) render(w http.ResponseWriter, status int, name string, d *pageData) {
	tt, ok := s.tmpls[name]
	if !ok {
		s.logger.Error("http: unknown template", "name", name)
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	var buf bytes.Buffer
	if err := tt.ExecuteTemplate(&buf, "layout.html", d); err != nil {
		s.logger.Error("http: template", "err", err, "name", name)
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}

// template funcs used by templates via methods on pageData.
func (d *pageData) Age(t uint32) string {
	if t == 0 {
		return ""
	}
	return humanAge(time.Since(time.Unix(int64(t), 0)))
}

func (d *pageData) FormatYTN(v int64) string {
	neg := v < 0
	if neg {
		v = -v
	}
	whole := v / 100_000_000
	frac := v % 100_000_000
	out := fmt.Sprintf("%d.%08d", whole, frac)
	// trim trailing zeros but keep at least 2 decimals
	out = strings.TrimRight(out, "0")
	if strings.HasSuffix(out, ".") {
		out += "00"
	}
	if neg {
		out = "-" + out
	}
	return out
}

// FormatYTN2 renders minimal units as YTN rounded to two decimals with
// thousands separators (used for large balance figures on the address page).
func (d *pageData) FormatYTN2(v int64) string {
	neg := v < 0
	if neg {
		v = -v
	}
	hundredths := (v + 500_000) / 1_000_000
	whole := hundredths / 100
	frac := hundredths % 100
	out := fmt.Sprintf("%s.%02d", fmtInt(whole), frac)
	if neg {
		out = "-" + out
	}
	return out
}

// ---- handlers ----

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	d := s.baseData("Home", false)
	if st, err := s.q.GetStats(r.Context()); err == nil {
		d.Stats = st
	}
	blocks, err := s.q.ListBlocks(r.Context(), -1, 15)
	if err != nil {
		s.logger.Warn("http: index blocks", "err", err)
	}
	d.Blocks = blocks
	diff := make([]float64, len(blocks))
	txs := make([]float64, len(blocks))
	for i, b := range blocks {
		diff[i] = b.Difficulty
		txs[i] = float64(b.TxCount)
	}
	d.DifficultySpark = sparklineSVG(reversedSeries(diff))
	d.TxSpark = sparklineSVG(reversedSeries(txs))
	s.render(w, http.StatusOK, "index", d)
}

func (s *Server) handleStatic(page string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.enforceGate(w, r, s.pageLimit, 1, true) {
			return
		}
		d := s.baseData(strings.Title(page), false)
		s.render(w, http.StatusOK, page, d)
	}
}

func (s *Server) handleRichList(w http.ResponseWriter, r *http.Request) {
	d := s.baseData("Rich List", false)
	entries, err := s.q.RichList(r.Context(), s.cfg.MaxPageSize)
	if err != nil {
		s.logger.Debug("http: richlist", "err", err)
	}
	d.Entries = entries
	s.render(w, http.StatusOK, "richlist", d)
}

func (s *Server) handleBlocks(w http.ResponseWriter, r *http.Request) {
	d := s.baseData("Blocks", true)
	before := int64(-1)
	if b := r.URL.Query().Get("before"); b != "" {
		if v, err := strconv.ParseInt(b, 10, 64); err == nil && v >= 0 {
			before = v
		}
	}
	limit := 25
	blocks, err := s.q.ListBlocks(r.Context(), before, limit)
	if err != nil {
		s.logger.Warn("http: blocks", "err", err)
	}
	d.Blocks = blocks
	if len(blocks) > 0 {
		oldest := blocks[len(blocks)-1].Height
		if oldest > 0 {
			d.NextURL = fmt.Sprintf("/blocks?before=%d", oldest-1)
		}
		if before >= 0 {
			tip, _ := s.q.Tip(r.Context())
			newer := before + int64(limit)
			if newer > tip.Height {
				newer = tip.Height
			}
			d.PrevURL = fmt.Sprintf("/blocks?before=%d", newer)
		}
	}
	if before >= 0 {
		tip, _ := s.q.Tip(r.Context())
		d.Page = int((tip.Height-before)/int64(limit)) + 1
	} else {
		d.Page = 1
	}
	s.render(w, http.StatusOK, "blocks", d)
}

func (s *Server) handleBlock(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	d := s.baseData("Block", true)
	blk, err := s.lookupBlock(r, id)
	if err != nil {
		d.Error = "Block not found."
		d.Title = "Block not found"
		s.render(w, http.StatusNotFound, "search", d)
		return
	}
	d.Block = blk
	d.Title = fmt.Sprintf("Block %d", blk.Height)
	d.BlockTime = time.Unix(int64(blk.Time), 0).UTC().Format("2006-01-02 15:04:05 UTC")
	s.render(w, http.StatusOK, "block", d)
}

func (s *Server) lookupBlock(r *http.Request, id string) (*query.BlockDetail, error) {
	if h, err := strconv.ParseInt(id, 10, 64); err == nil {
		return s.q.BlockByHeight(r.Context(), h)
	}
	if len(id) == 64 {
		if hash, err := chain.FromDisplayHex(id); err == nil {
			return s.q.BlockByHash(r.Context(), hash)
		}
	}
	return nil, fmt.Errorf("invalid block id")
}

func (s *Server) handleTx(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	d := s.baseData("Transaction", true)
	txid, err := chain.FromDisplayHex(id)
	if err != nil {
		d.Error = "Invalid transaction ID."
		s.render(w, http.StatusBadRequest, "search", d)
		return
	}
	tx, err := s.q.TxByID(r.Context(), txid)
	if err != nil {
		d.Error = "Transaction not found."
		s.render(w, http.StatusNotFound, "search", d)
		return
	}
	d.Tx = tx
	d.Title = "Transaction " + tx.TxID[:16]
	d.TxTime = time.Unix(int64(tx.Time), 0).UTC().Format("2006-01-02 15:04:05 UTC")
	if d.Tip != nil && tx.Height >= 0 {
		d.TxConfirmations = d.Tip.Height - tx.Height + 1
	}
	if !tx.IsCoinbase {
		var inSum int64
		known := true
		for _, iv := range tx.Inputs {
			if !iv.ValueKnown {
				known = false
				break
			}
			inSum += iv.Value
		}
		if known {
			d.TxFee = fmtYTN(inSum - tx.ValueOut)
			d.TxFeeKnown = true
		}
	}
	s.render(w, http.StatusOK, "tx", d)
}

func (s *Server) handleAddress(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	d := s.baseData("Address", true)
	cursor := r.URL.Query().Get("cursor")
	addr, _, err := s.q.Address(r.Context(), id, cursor, s.cfg.MaxPageSize)
	if err != nil {
		d.Error = "Address not found or not yet indexed."
		s.render(w, http.StatusNotFound, "search", d)
		return
	}
	d.Addr = addr
	d.Title = "Address " + shortAddr(id)
	if addr.NextCursor != "" {
		d.NextURL = "/address/" + id + "?cursor=" + addr.NextCursor
	}
	s.render(w, http.StatusOK, "address", d)
}

func shortAddr(a string) string {
	if len(a) > 18 {
		return a[:9] + "…" + a[len(a)-6:]
	}
	return a
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	d := s.baseData("Search", true)
	if q == "" || len(q) > 96 {
		d.Error = "Please enter a block height, block hash, transaction ID, or address."
		s.render(w, http.StatusBadRequest, "search", d)
		return
	}
	kind, value, err := s.q.Search(r.Context(), q)
	if err != nil {
		d.Error = "No matching block, transaction, or address was found."
		s.render(w, http.StatusNotFound, "search", d)
		return
	}
	d.Kind = kind
	d.Value = value
	switch kind {
	case "block":
		d.URL = "/block/" + value
	case "tx":
		d.URL = "/tx/" + value
	case "address":
		d.URL = "/address/" + value
	}
	w.Header().Set("Location", d.URL)
	s.render(w, http.StatusOK, "search", d)
}

func (s *Server) handleRobots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte(seo.RobotsTxt(s.baseURL)))
}

func (s *Server) handleSitemap(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	var lastMod time.Time
	if tip, err := s.q.Tip(r.Context()); err == nil && tip.Time > 0 {
		lastMod = time.Unix(int64(tip.Time), 0)
	}
	w.Write([]byte(seo.Sitemap(s.baseURL, lastMod)))
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	// Do not leak secrets or paths.
	status := map[string]interface{}{"status": "ok"}
	code := http.StatusOK
	if h, err := s.q.Tip(r.Context()); err == nil {
		status["height"] = h.Height
		status["mode"] = h.Mode
		status["phase"] = h.Phase
		if h.Height < 0 {
			status["status"] = "starting"
		}
	} else {
		status["status"] = "degraded"
		code = http.StatusServiceUnavailable
	}
	// Verify store reachable with a cheap read.
	if _, err := s.st.Get(schema.MetaChainTip); err != nil && err != store.ErrNotFound {
		status["status"] = "degraded"
		code = http.StatusServiceUnavailable
	}
	s.writeJSON(w, code, status)
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	// Metrics only from localhost to avoid exposing internals publicly.
	ip := s.clientIP(r)
	if ip != "127.0.0.1" && ip != "::1" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	if s.met != nil {
		s.met.WriteTo(w)
	}
}
