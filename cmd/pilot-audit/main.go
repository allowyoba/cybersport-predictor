// Command pilot-audit emits a read-only query for the operator's psql session.
package main

import (
	"fmt"

	pg "cybersport-predictor/internal/adapter/postgres"
)

func main() {
	fmt.Println(pg.PilotAuditSQL + ";")
}
