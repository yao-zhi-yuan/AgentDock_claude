package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
)

// treeHasher accumulates a deterministic content digest of a set of files,
// independent of walk order (paths are sorted before folding). Used by the e2e
// demo to bind a verification report to the exact tree it ran against.
type treeHasher struct {
	entries map[string]string // rel path -> content hash
}

func newTreeHasher() *treeHasher { return &treeHasher{entries: map[string]string{}} }

func (h *treeHasher) add(rel string, content []byte) {
	sum := sha256.Sum256(content)
	h.entries[rel] = hex.EncodeToString(sum[:])
}

func (h *treeHasher) sum() string {
	keys := make([]string, 0, len(h.entries))
	for k := range h.entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	acc := sha256.New()
	for _, k := range keys {
		fmt.Fprintf(acc, "%s\x00%s\n", k, h.entries[k])
	}
	return hex.EncodeToString(acc.Sum(nil))
}
