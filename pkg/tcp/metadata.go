package tcp

import (
	"context"
	"sync"
)

// PluginMetadataKey is the key a Yaegi plugin passes to ctx.Value to get the connection metadata map.
// Plugins cannot import Traefik types, so the plugin bridge answers this string key
// instead of storing the map under it, which keeps Traefik's own context keys collision-free.
const PluginMetadataKey = "metadata"

type metadataKey struct{}

// WithMetadata returns a context that carries a metadata map.
// It is a sync.Map because a plugin may write from its own goroutines, and an unsynchronized map would crash Traefik.
// It also belongs to the standard library, so interpreted code can use it.
// An existing map is left in place: every middleware of the connection must share that object.
func WithMetadata(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if Metadata(ctx) != nil {
		return ctx
	}
	return context.WithValue(ctx, metadataKey{}, &sync.Map{})
}

// Metadata returns the per-connection metadata map, or nil when the context has none.
func Metadata(ctx context.Context) *sync.Map {
	if ctx == nil {
		return nil
	}
	metadata, _ := ctx.Value(metadataKey{}).(*sync.Map)
	return metadata
}
