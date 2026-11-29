// Package mediaassetfixture holds the shared fakes for tests of the retained media-asset tree:
// a passing derivative verification and a fixed storage meter. It imports no filler package, so
// the filler packages that testkit itself imports can use it without a cycle.
package mediaassetfixture

import (
	"context"

	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
)

// DerivativeQC is the verification a passing derivative reports: fast-start, completely
// decodable and seekable, with keyframes every keyframeSeconds. A derivative with audio measures
// at targetLUFS (or -21 LUFS when no target is set) with a finite true peak; a silent one reports
// loudness as unavailable.
func DerivativeQC(durationMs int64, keyframeSeconds int, hadAudio bool, targetLUFS float64) tools.DerivativeQC {
	loudness := tools.ConditioningLoudness{TruePeak: tools.ConditioningTruePeak{State: tools.TruePeakUnavailable}}
	if hadAudio {
		integrated := -21.0
		if targetLUFS != 0 {
			integrated = targetLUFS
		}
		loudness = tools.ConditioningLoudness{
			IntegratedLUFS: integrated, Available: true,
			TruePeak: tools.ConditioningTruePeak{State: tools.TruePeakFinite, DBTP: -2},
		}
	}
	gap := int64(keyframeSeconds) * 1000
	return tools.DerivativeQC{
		Version: tools.DerivativeQCVersion, FastStart: true, CompleteDecode: true, Seekable: true,
		MaxVideoKeyframeGapMs: gap, TerminalKeyframeGapMs: min(gap, durationMs), Loudness: loudness,
	}
}

// CapacityMeter is a storage governor meter that reports one fixed measurement and no bytes
// already managed in any domain.
type CapacityMeter struct {
	Measurement storagegovernor.Measurement
}

func (m CapacityMeter) Measure(context.Context, string) (storagegovernor.Measurement, error) {
	return m.Measurement, nil
}

func (CapacityMeter) ManagedBytes(context.Context, string, storagegovernor.Domain) (int64, error) {
	return 0, nil
}
