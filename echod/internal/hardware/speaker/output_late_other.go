//go:build dot || spot || panel

package speaker

import "time"

// boardOutputLate is nothing on a Dot, a Spot or a panel: their cards' delay counts all there is
// (OutputExtra).
const boardOutputLate time.Duration = 0
