//go:build !linux

package main

import "context"

func startEmbeddedES(context.Context) func() { return func() {} }
