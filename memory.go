package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
)

const cgroupMemoryLimit = "/sys/fs/cgroup/memory.max"

// limitMemory makes the garbage collector work harder near the memory limit of the container instead of
// growing past it. The runtime sees the container's CPU limit by itself, but not this one. GOMEMLIMIT wins.
func limitMemory() error {
	if _, ok := os.LookupEnv("GOMEMLIMIT"); ok {
		return nil
	}
	content, err := os.ReadFile(cgroupMemoryLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // not in a container
	}
	if err != nil {
		return err
	}
	limit, limited, err := softLimit(string(content))
	if err != nil {
		return fmt.Errorf("%s: %w", cgroupMemoryLimit, err)
	}
	if limited {
		debug.SetMemoryLimit(limit)
	}
	return nil
}

// softLimit leaves a tenth for what the garbage collector does not count.
func softLimit(memoryMax string) (limit int64, limited bool, err error) {
	text := strings.TrimSpace(memoryMax)
	if text == "max" {
		return 0, false, nil
	}
	limit, err = strconv.ParseInt(text, 10, 64)
	return limit / 10 * 9, err == nil, err
}
