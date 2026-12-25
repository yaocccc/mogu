package runtime

import (
	"fmt"
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	if os.Getenv("GORACE") == "" {
		// Child test processes under -race inherit TSAN's 1s atexit sleep;
		// two nested test binaries (reaper + writer) would exceed writerExitGrace.
		_ = os.Setenv("GORACE", "atexit_sleep_ms=0")
	}
	ownedHome := ""
	if os.Getenv("MOGU_RUNTIME_TEST_HOME") == "" {
		home, err := os.MkdirTemp("", "mogu-runtime-test-home-")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		ownedHome = home
		_ = os.Setenv("HOME", home)
		_ = os.Setenv("MOGU_RUNTIME_TEST_HOME", home)
	}
	code := m.Run()
	if ownedHome != "" {
		_ = os.RemoveAll(ownedHome)
	}
	os.Exit(code)
}
