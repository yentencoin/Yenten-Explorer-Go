package rpc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/chain"
)

func mockServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string        `json:"method"`
			Params []interface{} `json:"params"`
			ID     interface{}   `json:"id"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		var result interface{}
		switch req.Method {
		case "getblockchaininfo":
			result = map[string]interface{}{
				"chain": "main", "blocks": 5, "bestblockhash": "00001828d845205a951f9609e011775e035b00c7fb476310261ef30460cdccab",
				"pruned": false, "verificationprogress": 1.0,
			}
		case "getbestblockhash":
			result = "00001828d845205a951f9609e011775e035b00c7fb476310261ef30460cdccab"
		case "getblockhash":
			result = "00001828d845205a951f9609e011775e035b00c7fb476310261ef30460cdccab"
		case "getblock":
			result = "00"
		case "echo":
			result = req.Params
		default:
			json.NewEncoder(w).Encode(map[string]interface{}{
				"result": nil, "error": map[string]interface{}{"code": -32601, "message": "method not found"}, "id": req.ID,
			})
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{"result": result, "error": nil, "id": req.ID})
	})
	return httptest.NewServer(mux)
}

func TestGetBlockchainInfo(t *testing.T) {
	srv := mockServer(t)
	defer srv.Close()
	c, err := New(Config{URL: srv.URL, User: "u", Password: "p"})
	if err != nil {
		t.Fatal(err)
	}
	info, err := c.GetBlockchainInfo(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.Blocks != 5 || info.Pruned {
		t.Fatalf("info = %+v", info)
	}
}

func TestGetBestBlockHash(t *testing.T) {
	srv := mockServer(t)
	defer srv.Close()
	c, _ := New(Config{URL: srv.URL})
	h, err := c.GetBestBlockHash(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := chain.MustHash("00001828d845205a951f9609e011775e035b00c7fb476310261ef30460cdccab")
	if h != want {
		t.Fatalf("hash = %s", h.String())
	}
}

func TestPrunedRejected(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"result": map[string]interface{}{"chain": "main", "blocks": 10, "pruned": true},
			"error":  nil, "id": 1,
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c, _ := New(Config{URL: srv.URL})
	src := NewSource(c)
	if _, err := src.NextBlocks(context.Background(), 0, 10); err == nil {
		t.Fatal("pruned node should be rejected as block source")
	}
}

func TestRPCMethodError(t *testing.T) {
	srv := mockServer(t)
	defer srv.Close()
	c, _ := New(Config{URL: srv.URL})
	if err := c.call(context.Background(), "nonexistent", []interface{}{}, nil); err == nil {
		t.Fatal("expected method error")
	}
}

func TestDecodeHex(t *testing.T) {
	b, err := decodeHex("deadbeef")
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 4 || b[0] != 0xde {
		t.Fatalf("decode = %x", b)
	}
	if _, err := decodeHex("xyz"); err == nil {
		t.Fatal("expected hex error")
	}
}
