package repository

import (
	"os"
	"testing"

	"github.com/datamitsu/datamitsu/internal/gittest"
)

func TestMain(m *testing.M) {
	gittest.Isolate()
	os.Exit(m.Run())
}
