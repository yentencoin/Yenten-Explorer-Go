package indexer

import (
	"os"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/schema"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/script"
	"github.com/yentencoin/Yenten-Explorer-Go/internal/store"
)

func openFile(path string) (*os.File, error) { return os.Open(path) }

// addrAggByString resolves an address string to its aggregate (test helper).
func addrAggByString(st *store.Store, addr string) (*schema.AddressAgg, error) {
	ver, h160, ok := script.DecodeAddress(addr)
	if !ok {
		return nil, store.ErrNotFound
	}
	aid, err := st.LookupAddrID(schema.MakeAddrIdentity(ver, h160))
	if err != nil {
		return nil, err
	}
	return st.GetAddrAgg(aid)
}
