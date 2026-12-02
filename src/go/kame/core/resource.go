package core

import (
	"kame/internal/mem"
	"strings"
)

type ResourceKind int

const (
	ResourceDefinition ResourceKind = iota
	ResourceTarget
	ResourceFile
	ResourceTask
	ResourceService
	ResourceGlob
	ResourceEnvironment
	ResourceTool
	ResourceOperation
	ResourceDiscovery
	ResourceDeclarationSource
)

// ResourceKey is owned by the allocator that created or cloned it.
type ResourceKey struct {
	Kind ResourceKind
	Name string
}

func NewResourceKey(_ mem.Allocator, kind ResourceKind, name string) ResourceKey {
	return ResourceKey{Kind: kind, Name: strings.Clone(name)}
}

func (k *ResourceKey) Clone(a mem.Allocator) ResourceKey {
	return NewResourceKey(a, k.Kind, k.Name)
}

func (k *ResourceKey) Free(a mem.Allocator) {
	mem.FreeString(a, k.Name)
	*k = ResourceKey{}
}
