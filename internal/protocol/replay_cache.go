package protocol

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	defaultReplayEntries    = 4096
	defaultReplayBytes      = 32 << 20
	defaultReplayTTL        = 24 * time.Hour
	maxOpenAIReasoningBytes = 1 << 20
)

type replayEntry struct {
	key     string
	data    []byte
	size    int
	expires time.Time
}

// ReplayCache is a bounded, TTL-expiring LRU for provider replay data and thinking signatures.
type ReplayCache struct {
	mu                          sync.Mutex
	entries                     map[string]*replayEntry
	order                       []string
	maxEntries, maxBytes, bytes int
	ttl                         time.Duration
}

// NewReplayCache constructs a bounded replay cache. Non-positive limits select defaults.
func NewReplayCache(maxEntries, maxBytes int, ttl time.Duration) *ReplayCache {
	if maxEntries <= 0 {
		maxEntries = defaultReplayEntries
	}
	if maxBytes <= 0 {
		maxBytes = defaultReplayBytes
	}
	if ttl <= 0 {
		ttl = defaultReplayTTL
	}
	return &ReplayCache{entries: make(map[string]*replayEntry), maxEntries: maxEntries, maxBytes: maxBytes, ttl: ttl}
}

// DefaultReplayCache is shared by translations which do not specify a cache.
var DefaultReplayCache = NewReplayCache(defaultReplayEntries, defaultReplayBytes, defaultReplayTTL)

func (c *ReplayCache) put(key string, data []byte) {
	if c == nil || len(data)+len(key) > c.maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	c.pruneExpired(now)
	if old := c.entries[key]; old != nil {
		c.bytes -= old.size
		delete(c.entries, key)
		c.removeOrder(key)
	}
	e := &replayEntry{key: key, data: append([]byte(nil), data...), size: len(key) + len(data), expires: now.Add(c.ttl)}
	c.entries[key] = e
	c.order = append(c.order, key)
	c.bytes += e.size
	for len(c.entries) > c.maxEntries || c.bytes > c.maxBytes {
		c.evictOldest()
	}
}
func (c *ReplayCache) get(key string) []byte {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	c.pruneExpired(now)
	e := c.entries[key]
	if e == nil {
		return nil
	}
	c.removeOrder(key)
	c.order = append(c.order, key)
	return append([]byte(nil), e.data...)
}
func (c *ReplayCache) removeOrder(key string) {
	for i, k := range c.order {
		if k == key {
			c.order = append(c.order[:i], c.order[i+1:]...)
			return
		}
	}
}
func (c *ReplayCache) evictOldest() {
	if len(c.order) == 0 {
		return
	}
	k := c.order[0]
	c.order = c.order[1:]
	if e := c.entries[k]; e != nil {
		c.bytes -= e.size
		delete(c.entries, k)
	}
}
func (c *ReplayCache) pruneExpired(now time.Time) {
	for k, e := range c.entries {
		if !now.Before(e.expires) {
			c.bytes -= e.size
			delete(c.entries, k)
			c.removeOrder(k)
		}
	}
}

func responseReplayKey(callID, name string, args map[string]any) string {
	if strings.TrimSpace(callID) != "" {
		return "responses:id:" + callID
	}
	b, _ := json.Marshal(args)
	h := sha256.Sum256(append([]byte(name+"\x00"), b...))
	return fmt.Sprintf("responses:args:%x", h)
}
func (c *ReplayCache) storeResponses(callID, name string, args map[string]any, call json.RawMessage, prefix []json.RawMessage) {
	blob, err := json.Marshal(responsesReplaySig{Call: append(json.RawMessage(nil), call...), Prefix: cloneRawMessages(prefix)})
	if err == nil {
		c.put(responseReplayKey(callID, name, args), blob)
	}
}
func (c *ReplayCache) lookupResponses(callID, name string, args map[string]any) (*responsesReplaySig, bool) {
	b := c.get(responseReplayKey(callID, name, args))
	if len(b) == 0 {
		return nil, false
	}
	var v responsesReplaySig
	if json.Unmarshal(b, &v) != nil {
		return nil, false
	}
	return &v, true
}

// openAIReasoningKeys binds plaintext reasoning to both a conversation and target.
// Store both keys so a client that drops the original tool-call ID can still replay.
func openAIReasoningKeys(sessionScope, targetRef, callID, name string, args map[string]any) (string, string) {
	if strings.TrimSpace(sessionScope) == "" || strings.TrimSpace(targetRef) == "" {
		return "", ""
	}
	namespace := sha256.Sum256([]byte(sessionScope + "\x00" + targetRef))
	prefix := fmt.Sprintf("openai:reasoning:%x:", namespace)
	var idKey, argsKey string
	if callID = strings.TrimSpace(callID); callID != "" {
		idKey = prefix + "id:" + callID
	}
	if strings.TrimSpace(name) != "" {
		if b, err := json.Marshal(args); err == nil {
			h := sha256.Sum256(append([]byte(name+"\x00"), b...))
			argsKey = fmt.Sprintf("%sargs:%x", prefix, h)
		}
	}
	return idKey, argsKey
}

func (c *ReplayCache) storeOpenAIReasoning(sessionScope, targetRef, callID, name string, args map[string]any, reasoning string) {
	if reasoning == "" || len(reasoning) > maxOpenAIReasoningBytes {
		return
	}
	idKey, argsKey := openAIReasoningKeys(sessionScope, targetRef, callID, name, args)
	if idKey != "" {
		c.put(idKey, []byte(reasoning))
	}
	if argsKey != "" {
		c.put(argsKey, []byte(reasoning))
	}
}

func (c *ReplayCache) lookupOpenAIReasoning(sessionScope, targetRef, callID, name string, args map[string]any) string {
	idKey, argsKey := openAIReasoningKeys(sessionScope, targetRef, callID, name, args)
	if idKey != "" {
		if reasoning := c.get(idKey); len(reasoning) > 0 {
			return string(reasoning)
		}
	}
	if argsKey != "" {
		return string(c.get(argsKey))
	}
	return ""
}

// Remember that this provider/model emitted Google's Chat extension. This
// also identifies deployments whose configured names do not mention Gemini.
func (c *ReplayCache) markGoogleChatSignatures(targetRef, endpoint string) {
	if targetRef != "" && endpoint != "" {
		c.put(googleChatSignatureKey(targetRef, endpoint), []byte{1})
	}
}

func (c *ReplayCache) hasGoogleChatSignatures(targetRef, endpoint string) bool {
	return targetRef != "" && endpoint != "" && len(c.get(googleChatSignatureKey(targetRef, endpoint))) != 0
}

func googleChatSignatureKey(targetRef, endpoint string) string {
	return "openai:google-signatures:" + endpoint + "\x00" + targetRef
}

func (c *ReplayCache) storeThinking(text, sig string) {
	if text == "" || sig == "" {
		return
	}
	h := sha256.Sum256([]byte(text))
	c.put(fmt.Sprintf("thinking:%x", h), []byte(sig))
}
func (c *ReplayCache) lookupThinking(text string) string {
	h := sha256.Sum256([]byte(text))
	return string(c.get(fmt.Sprintf("thinking:%x", h)))
}
func cloneRawMessages(src []json.RawMessage) []json.RawMessage {
	out := make([]json.RawMessage, len(src))
	for i := range src {
		out[i] = append(json.RawMessage(nil), src[i]...)
	}
	return out
}
