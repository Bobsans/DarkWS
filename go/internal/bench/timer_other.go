//go:build !windows

package main

import "time"

var origin = time.Now()

const ticksPerSecond = int64(time.Second)

func ticks() int64 { return time.Since(origin).Nanoseconds() }
