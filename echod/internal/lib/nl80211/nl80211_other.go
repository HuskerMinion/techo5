//go:build !linux

package nl80211

// Signal has nothing to ask where there is no netlink.
func Signal(string) (int, error) { return 0, ErrNotWireless }

func notWireless(err error) error {
	if err == nil {
		return ErrNotWireless
	}
	return err
}

func unsupported(error) bool { return false }
