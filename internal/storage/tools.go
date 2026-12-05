//go:build tools

// Package storage holds what storm generates from internal/storage/model.
//
// This file only pins storm's generator into go.mod, which `storm generate`
// needs to build its bootstrap; the tools build tag keeps it out of every
// real build.
package storage

import _ "github.com/gsoultan/storm/v2/tool"
