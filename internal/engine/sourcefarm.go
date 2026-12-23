package engine

import (
	"fmt"

	"github.com/datamitsu/datamitsu/internal/env"
)

func (e *Engine) initSourceFarm() error {
	if err := e.vm.Set("datamitsuSourceFarmVarName", env.SourceFarmVarName()); err != nil {
		return fmt.Errorf("register source farm variable name: %w", err)
	}
	return nil
}
