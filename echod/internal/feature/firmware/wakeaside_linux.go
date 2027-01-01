package firmware

import (
	"context"
	"os"
	"path/filepath"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

func init() {
	store := vendorwake.StoreDir
	if store == "" {
		return
	}
	dir := vendorwake.StoreFilesDir(store)
	update.TheWakeFiles = &update.WakeFiles{
		Dir: func() string {
			if _, err := os.Stat(filepath.Join(dir, vendorwake.ManifestName)); err != nil {
				return ""
			}
			return dir
		},
		Size: func() (int64, error) { return vendorwake.TreeBytes(dir) },
		SetAside: func(ctx context.Context) (func() error, error) {
			a, err := vendorwake.SetAside(ctx, store)
			if err != nil {
				return nil, err
			}
			return a.PutBack, nil
		},
		Away:    func() bool { return vendorwake.IsAside(store) },
		Recover: func() { vendorwake.RecoverAside(store) },
	}
}
