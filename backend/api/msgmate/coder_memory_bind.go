package msgmate

import (
	"strings"
	"sync"

	"backend/agentdefaults"
	"backend/codercontext"
	"backend/codermemory"
)

// coderMemory is the process-wide coding-interaction memory (ci#1668). The
// hive-mind storage/search half stays in the private integration, which plugs
// itself in through SetCoderMemoryRemote; until then lookups are answered from
// the local index only and still work.
var (
	coderMemoryMu      sync.RWMutex
	coderMemoryRemote  codermemory.Remote
	coderMemoryIndex   *codermemory.Index
	coderMemoryIndexMu sync.Mutex
)

// currentCoderMemoryIndex returns the index bound to the installed remote,
// rebuilding it when the integration (re)installs one.
func currentCoderMemoryIndex() *codermemory.Index {
	coderMemoryMu.RLock()
	remote := coderMemoryRemote
	coderMemoryMu.RUnlock()

	coderMemoryIndexMu.Lock()
	defer coderMemoryIndexMu.Unlock()
	if coderMemoryIndex == nil || coderMemoryIndex.Remote() != remote {
		coderMemoryIndex = codermemory.NewIndex(remote)
	}
	return coderMemoryIndex
}

// SetCoderMemoryRemote installs the hive-mind side of the coding memory. It is
// called once by the integration wiring; passing nil detaches it again.
func SetCoderMemoryRemote(remote codermemory.Remote) {
	coderMemoryMu.Lock()
	coderMemoryRemote = remote
	coderMemoryMu.Unlock()
	coderMemoryIndexMu.Lock()
	coderMemoryIndex = nil
	coderMemoryIndexMu.Unlock()
}

// RecordCodingInteraction stores one completion record and observes it to the
// hive mind. Lanes call this when they finish a ticket.
func RecordCodingInteraction(record codermemory.Record) error {
	return currentCoderMemoryIndex().Record(record)
}

// LookupCodingInteractions answers a prior-interaction lookup for the plan and
// implement lanes (reference and/or semantic).
func LookupCodingInteractions(query codermemory.Query, scope codermemory.Scope) []codermemory.Match {
	return currentCoderMemoryIndex().Search(query, scope)
}

// CoderMemoryDigest renders the bounded, cited digest of prior coding
// interactions for a lookup.
func CoderMemoryDigest(query codermemory.Query, scope codermemory.Scope) string {
	idx := currentCoderMemoryIndex()
	return idx.Digest(idx.Search(query, scope))
}

// CoderMemoryStats reports the lookup/record telemetry of the current index.
func CoderMemoryStats() codermemory.Stats {
	return currentCoderMemoryIndex().Stats()
}

// coderContextBlockText returns the workspace context text currently attached to
// the tool init payload (empty when none is attached yet).
func coderContextBlockText(toolInit map[string]interface{}) string {
	selector, ok := toolInit[agentdefaults.WorkspaceSelectorTool].(map[string]interface{})
	if !ok || selector == nil {
		return ""
	}
	text, _ := selector[coderContextInitKey].(string)
	return text
}

// AttachPriorInteractionDigest appends a prior-interaction digest to the coder
// workspace context block attached to the tool init payload, keeping the whole
// packet inside the coder context byte budget. An empty digest, or a payload
// without a bound workspace block, leaves the payload untouched.
func AttachPriorInteractionDigest(toolInit map[string]interface{}, digest string) {
	digest = strings.TrimSpace(digest)
	if toolInit == nil || digest == "" {
		return
	}
	base := coderContextBlockText(toolInit)
	if base == "" {
		// Without a bound workspace block there is nothing bounded to append
		// to; the digest would grow the payload unbudgeted.
		return
	}
	AttachCoderContextBlock(toolInit, codermemory.PacketContext(base, digest, codercontext.MaxBlockBytes()))
}
