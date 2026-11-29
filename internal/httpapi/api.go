package httpapi

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
)

// ---- JSON API handlers (read-only, public) ----

func (s *Server) apiTip(w http.ResponseWriter, r *http.Request) {
	if !s.enforceGate(w, r, s.apiLimit, 1, false) {
		return
	}
	tip, err := s.q.Tip(r.Context())
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "tip unavailable")
		return
	}
	s.writeJSON(w, http.StatusOK, tip)
}

func (s *Server) apiStats(w http.ResponseWriter, r *http.Request) {
	if !s.enforceGate(w, r, s.apiLimit, 2, false) {
		return
	}
	st, err := s.q.GetStats(r.Context())
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "stats unavailable")
		return
	}
	s.writeJSON(w, http.StatusOK, st)
}

func (s *Server) apiBlocks(w http.ResponseWriter, r *http.Request) {
	before := int64(-1)
	if b := r.URL.Query().Get("before"); b != "" {
		v, err := strconv.ParseInt(b, 10, 64)
		if err != nil || v < 0 {
			s.writeAPIError(w, http.StatusBadRequest, "invalid before parameter")
			return
		}
		before = v
	}
	limit := s.pageParam(r)
	blocks, err := s.q.ListBlocks(r.Context(), before, limit)
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "query failed")
		return
	}
	var next int64 = -1
	if len(blocks) > 0 && blocks[len(blocks)-1].Height > 0 {
		next = blocks[len(blocks)-1].Height - 1
	}
	s.writeJSON(w, http.StatusOK, map[string]interface{}{
		"blocks":      blocks,
		"next_before": next,
		"count":       len(blocks),
	})
}

func (s *Server) apiBlock(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	blk, err := s.lookupBlock(r, id)
	if err != nil {
		s.writeAPIError(w, http.StatusNotFound, "block not found")
		return
	}
	s.writeJSON(w, http.StatusOK, blk)
}

func (s *Server) apiTx(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	txid, err := chain.FromDisplayHex(id)
	if err != nil {
		s.writeAPIError(w, http.StatusBadRequest, "invalid txid")
		return
	}
	tx, err := s.q.TxByID(r.Context(), txid)
	if err != nil {
		s.writeAPIError(w, http.StatusNotFound, "transaction not found")
		return
	}
	s.writeJSON(w, http.StatusOK, tx)
}

func (s *Server) apiAddress(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cursor := r.URL.Query().Get("cursor")
	addr, _, err := s.q.Address(r.Context(), id, cursor, s.pageParam(r))
	if err != nil {
		s.writeAPIError(w, http.StatusNotFound, "address not found")
		return
	}
	s.writeJSON(w, http.StatusOK, addr)
}

func (s *Server) apiRichList(w http.ResponseWriter, r *http.Request) {
	limit := s.pageParam(r)
	if limit > 500 {
		limit = 500
	}
	entries, err := s.q.RichList(r.Context(), limit)
	if err != nil {
		s.writeJSON(w, http.StatusOK, map[string]interface{}{"entries": []interface{}{}, "note": "rich list not yet computed"})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]interface{}{"entries": entries, "count": len(entries)})
}

func (s *Server) apiSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" || len(q) > 96 {
		s.writeAPIError(w, http.StatusBadRequest, "invalid query")
		return
	}
	kind, value, err := s.q.Search(r.Context(), q)
	if err != nil {
		s.writeAPIError(w, http.StatusNotFound, "not found")
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"type": kind, "value": value})
}

func (s *Server) pageParam(r *http.Request) int {
	p := s.cfg.MaxPageSize
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			if n > s.cfg.MaxPageSize {
				n = s.cfg.MaxPageSize
			}
			p = n
		}
	}
	return p
}
