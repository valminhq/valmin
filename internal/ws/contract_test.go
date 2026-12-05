package ws

import (
	"testing"

	"github.com/valminhq/valmin/internal/contracttest"
)

// TestContract checks the server messages the SPA's socket types are checked against, and
// rewrites them under make contract.
func TestContract(t *testing.T) {
	contracttest.Check(t, "ws", map[string]contracttest.View{
		"subscribed":   {Full: contracttest.Full[subscribedMsg](), Zero: subscribedMsg{}},
		"console":      {Full: contracttest.Full[ConsoleMsg](), Zero: ConsoleMsg{}},
		"stats":        {Full: contracttest.Full[StatsMsg](), Zero: StatsMsg{}},
		"state":        {Full: contracttest.Full[StateMsg](), Zero: StateMsg{}},
		"join_code":    {Full: contracttest.Full[JoinCodeMsg](), Zero: JoinCodeMsg{}},
		"maintenance":  {Full: contracttest.Full[MaintenanceMsg](), Zero: MaintenanceMsg{}},
		"mods":         {Full: contracttest.Full[ModsMsg](), Zero: ModsMsg{}},
		"job":          {Full: contracttest.Full[JobMsg](), Zero: JobMsg{}},
		"gap":          {Full: contracttest.Full[gapMsg](), Zero: gapMsg{}},
		"stream.reset": {Full: contracttest.Full[resetMsg](), Zero: resetMsg{}},
		"pong":         {Full: contracttest.Full[pongMsg](), Zero: pongMsg{}},
		"error":        {Full: contracttest.Full[errorMsg](), Zero: errorMsg{}},
	})
}
