package session

import (
	_ "embed"
	"fmt"

	"github.com/undervoke/agent-protocol-kit/internal/host"
)

//go:embed support.tsv
var supportTable string

// Capability is one row of support.tsv: whether APK provides a feature of a
// protocol on a surface, and the versions that is based on.
type Capability struct {
	Protocol string `json:"protocol"`
	Feature  string `json:"feature"`
	// Support is native, adapter when APK adds logic to a harness that lacks
	// the feature, unsupported, or unknown.
	Support         string `json:"support"`
	MinVersion      string `json:"min_version,omitempty"`
	VerifiedVersion string `json:"verified_version,omitempty"`
	Note            string `json:"note,omitempty"`
}

// Capabilities are the features of one surface at one harness version.
type Capabilities []Capability

// Capabilities reports what the surface supports. An empty version means the
// caller does not know it, and reports support without a version check.
func (s Surface) Capabilities(version string) (Capabilities, error) {
	// A misspelled surface would otherwise look like one that supports nothing.
	// Delete when Surface is no longer a string.
	if s.Harness() == "" {
		return nil, fmt.Errorf("unknown surface %q", s)
	}
	var list Capabilities
	for _, r := range host.Rows(supportTable) {
		if Surface(r[2]) != s {
			continue
		}
		c := Capability{r[0], r[1], r[3], r[4], r[5], r[6]}
		if version != "" && c.MinVersion != "" && host.Older(version, c.MinVersion) {
			c.Support = "unsupported"
			c.Note = "needs version " + c.MinVersion
		}
		list = append(list, c)
	}
	return list, nil
}

// Supports reports whether APK provides the feature.
func (c Capabilities) Supports(protocol, feature string) bool {
	support := c.Find(protocol, feature).Support
	return support == "native" || support == "adapter"
}

// Find returns the row of a feature, which is empty when there is none.
func (c Capabilities) Find(protocol, feature string) Capability {
	for _, row := range c {
		if row.Protocol == protocol && row.Feature == feature {
			return row
		}
	}
	return Capability{}
}
