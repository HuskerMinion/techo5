package firmware

// FailForTests is for other packages' tests (feature/display's, which draw the Updates row): the last
// install failed for why, as Failed says, until restore is called. The daemon never calls it.
func FailForTests(why string) (restore func()) {
	u := Get()
	u.mu.Lock()
	saved := u.failed
	u.failed = why
	u.mu.Unlock()
	return func() {
		u.mu.Lock()
		u.failed = saved
		u.mu.Unlock()
	}
}
