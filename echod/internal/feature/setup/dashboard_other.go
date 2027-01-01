//go:build dot

package setup

import (
	"net/http"
	"slices"
)

// The Dot has no screen, so nothing to set for a dashboard.
func dashboardSection(http.ResponseWriter, string) {}

func saveDashboard(*http.Request) string { return tr("web_dashboard_no_dashboard_page") }

func dashboardPanelSection(http.ResponseWriter, string) {}

func saveDashboardPanel(*http.Request) string { return tr("web_dashboard_no_dashboard_page") }

// A Dot has no screen to show photos on, so no Photos tab.
func init() {
	tabs = slices.DeleteFunc(tabs, func(t tab) bool { return t.id == "photos" })
}
