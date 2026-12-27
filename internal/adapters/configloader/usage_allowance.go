package configloader

import (
	"errors"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func (l *Loader) UsageAllowanceSignal() (domain.UsageAllowanceSignal, error) {
	userCfg, _, err := l.parseUserConfig()
	if err != nil {
		return domain.UsageAllowanceSignal{}, err
	}
	signal := userCfg.UsageAllowanceSignal
	if signal.Variable == "" || signal.AvailableValue == "" {
		return domain.UsageAllowanceSignal{}, errors.New("user config sets no complete usageAllowanceSignal")
	}
	return signal, nil
}
