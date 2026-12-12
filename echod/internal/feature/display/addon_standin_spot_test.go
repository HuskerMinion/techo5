//go:build spot

package display

func assistantShowsPage(d *Display, page string) bool { return d.showPageSpot(page) }

func standinForecastUp(d *Display) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.menuOpen && d.menuMode == modeWeather
}
