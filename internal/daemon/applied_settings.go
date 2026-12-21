package daemon

import "github.com/yaocccc/mogu/internal/daemon/driver"

func actualRoute(i driver.Instance, provider, model string) string {
	rows, e := instanceRoutes(i, []driver.RouteModel{{Model: driver.Model{Provider: provider, ID: model}}})
	if e != nil || len(rows) != 1 {
		return ""
	}
	return rows[0].RouteID
}
