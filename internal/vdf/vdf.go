// Package vdf parses Valve's KeyValues formats: the text format used by
// libraryfolders.vdf, appmanifest_*.acf and localconfig.vdf, and the binary
// format used inside appinfo.vdf.
//
// A document is a tree of Nodes. A node either holds a string value or a list
// of children; keys are not unique in KeyValues, so children keep their order
// and duplicates. Lookups are case-insensitive because Steam itself is not
// consistent ("apps" vs "Apps", "LibraryFolders" vs "libraryfolders").
package vdf

import (
	"strconv"
	"strings"
)

// Node is a KeyValues entry.
type Node struct {
	Key      string
	Value    string // set when the node is a leaf
	Children []*Node
	isObject bool
}

// IsObject reports whether the node is a section ({ ... }) rather than a value.
func (n *Node) IsObject() bool { return n != nil && n.isObject }

// NewObject returns an empty section node.
func NewObject(key string) *Node { return &Node{Key: key, isObject: true} }

// NewValue returns a leaf node.
func NewValue(key, value string) *Node { return &Node{Key: key, Value: value} }

// Child returns the first direct child whose key matches (case-insensitive).
func (n *Node) Child(key string) *Node {
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if strings.EqualFold(c.Key, key) {
			return c
		}
	}
	return nil
}

// Get walks a path of keys and returns the node, or nil if any step is missing.
func (n *Node) Get(path ...string) *Node {
	cur := n
	for _, k := range path {
		cur = cur.Child(k)
		if cur == nil {
			return nil
		}
	}
	return cur
}

// String returns the value at path, or "" if missing or not a leaf.
func (n *Node) String(path ...string) string {
	c := n.Get(path...)
	if c == nil || c.isObject {
		return ""
	}
	return c.Value
}

// Int64 returns the value at path parsed as an integer, or 0.
func (n *Node) Int64(path ...string) int64 {
	s := strings.TrimSpace(n.String(path...))
	if s == "" {
		return 0
	}
	if v, err := strconv.ParseInt(s, 10, 64); err == nil {
		return v
	}
	if v, err := strconv.ParseUint(s, 10, 64); err == nil {
		return int64(v)
	}
	return 0
}

// Add appends a child and returns it.
func (n *Node) Add(c *Node) *Node {
	n.isObject = true
	n.Children = append(n.Children, c)
	return c
}
