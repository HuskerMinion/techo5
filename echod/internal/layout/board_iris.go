//go:build dot && iris

package layout

const boardIris = "iris"

func buildBoard() (board, model, name string) {
	return boardIris, "Lenovo Smart Clock Essential (iris)", "Smart Clock"
}

func Cannoli() bool { return false }
func Brownie() bool { return false }
func Churro() bool  { return false }
func Lidar() bool   { return false }
