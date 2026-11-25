// Package pixelita exposes the same typed image operations used by the CLI.
// Optimize previews by default. Writing requires Apply; source replacement and
// deletion require their separate explicit flags.
package pixelita

import (
	"context"

	"github.com/keshon/pixelita/internal/engine"
	"github.com/keshon/pixelita/result"
)

type InspectRequest struct {
	Context context.Context
	Paths   []string
	Measure bool
	Jobs    int
}
type OptimizeRequest struct {
	// ColorProfile is preserve (default) or srgb for supported RGB ICC matrix/TRC conversion.
	ColorProfile     string
	Context          context.Context
	Paths            []string
	OutDir           string
	Apply            bool
	Overwrite        bool
	Replace          bool
	DeleteSource     bool
	Format           string
	ExactPixels      bool
	PreserveMetadata bool
	Widths           []int
	MinGain          *float64
	MinPSNR          *float64
	MinSSIM          *float64
	Jobs             int
}
type Report = result.Report
type Item = result.Item
type Capability struct {
	ID                 string   `json:"id"`
	Intents            []string `json:"intents"`
	InputFormats       []string `json:"inputFormats"`
	OutputFormat       string   `json:"outputFormat"`
	Lossiness          string   `json:"lossiness"`
	Dimensions         string   `json:"dimensions"`
	Alpha              string   `json:"alpha"`
	Pixels             string   `json:"pixels"`
	Metadata           string   `json:"metadata"`
	Verification       string   `json:"verification"`
	DestructiveEffects []string `json:"destructiveEffects,omitempty"`
	Automatic          bool     `json:"automatic"`
}

func Inspect(req InspectRequest) (*Report, error) {
	return finish(engine.Inspect(engine.InspectRequest(req)))
}

func Optimize(req OptimizeRequest) (*Report, error) {
	plan, err := engine.BuildOptimizePlan(engine.OptimizeRequest(req))
	if err != nil {
		return nil, err
	}
	return finish(engine.ExecuteOptimize(plan), nil)
}

type CompareRequest struct {
	A, B             string
	MinPSNR, MinSSIM float64
	StrictSize       bool
}

func Compare(req CompareRequest) (*Report, error) {
	return finish(engine.Compare(engine.CompareRequest{A: req.A, B: req.B, MinPSNR: req.MinPSNR, MinSSIM: req.MinSSIM, StrictSize: req.StrictSize}))
}

// Native consumers need the same accounting that CLI rendering finalizes.
func finish(rep *Report, err error) (*Report, error) {
	if rep != nil {
		rep.Finish()
	}
	return rep, err
}

func Capabilities() []Capability {
	catalog := engine.Capabilities()
	out := make([]Capability, len(catalog))
	for i, capability := range catalog {
		out[i] = Capability(capability)
	}
	return out
}
