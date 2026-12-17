//go:build !dot

package display

import (
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// Stepping through the camera list follows the list's order, wraps around either end, and does nothing
// when there is no other camera to step to (#930).
func TestNextCameraFollowsListOrderAndWraps(t *testing.T) {
	if got := nextCamera(nil, "camera.front_door", +1); got != "" {
		t.Errorf("empty list stepped to %q, want empty", got)
	}
	one := []config.Camera{{Entity: "camera.front_door", Name: "Front door"}}
	if got := nextCamera(one, "camera.front_door", +1); got != "" {
		t.Errorf("single camera +1 stepped to %q, want empty", got)
	}
	if got := nextCamera(one, "camera.front_door", -1); got != "" {
		t.Errorf("single camera -1 stepped to %q, want empty", got)
	}
	if got := nextCamera(one, "camera.unlisted", +1); got != "camera.front_door" {
		t.Errorf("unlisted current with one camera stepped to %q, want camera.front_door", got)
	}

	cams := []config.Camera{
		{Entity: "camera.front_door", Name: "Front door"},
		{Entity: "camera.deck", Name: "Deck"},
		{Entity: "camera.garage", Name: "Garage"},
	}
	for _, tc := range []struct {
		current string
		by      int
		want    string
	}{
		{"camera.front_door", +1, "camera.deck"},
		{"camera.deck", +1, "camera.garage"},
		{"camera.garage", +1, "camera.front_door"},
		{"camera.front_door", -1, "camera.garage"},
		{"camera.garage", -1, "camera.deck"},
		{"camera.deck", -1, "camera.front_door"},
		{"camera.unlisted", +1, "camera.deck"},
		{"camera.unlisted", -1, "camera.garage"},
	} {
		if got := nextCamera(cams, tc.current, tc.by); got != tc.want {
			t.Errorf("nextCamera(%q, %+d) = %q, want %q", tc.current, tc.by, got, tc.want)
		}
	}
}

// Only a plain single camera view steps on a sideways swipe: a captioned notification view must not be
// replaced without telling Home Assistant, and the camera grid is not one place on the list (#930).
func TestCanStepCameraExcludesCaptionsAndGrid(t *testing.T) {
	for name, tc := range map[string]struct {
		v    home.CameraView
		want bool
	}{
		"plain camera": {
			v:    home.CameraView{Entity: "camera.front_door"},
			want: true,
		},
		"captioned notification": {
			v: home.CameraView{
				Entity:  "camera.front_door",
				Caption: &home.Caption{ID: "1", Title: "Doorbell", Message: "Someone is at the door"},
			},
			want: false,
		},
		"wordless notification picture": {
			v:    home.CameraView{Entity: "camera.front_door", Caption: &home.Caption{ID: "2"}},
			want: false,
		},
		"camera grid": {
			v: home.CameraView{
				Entity: home.GridEntity,
				Grid:   []home.GridCell{{Entity: "camera.front_door"}, {Entity: "camera.deck"}},
			},
			want: false,
		},
		"grid entity without cells": {
			v:    home.CameraView{Entity: home.GridEntity},
			want: false,
		},
	} {
		if got := canStepCamera(tc.v); got != tc.want {
			t.Errorf("%s: canStepCamera = %v, want %v", name, got, tc.want)
		}
	}
}

// stepCameraView follows the device's configured Camera list order (the same order the drawer and grid
// read from home.Get().Cameras()) and refuses to replace captioned notification views or grids (#930).
func TestStepCameraViewRespectsCameraOrderAndRules(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	cams := []config.Camera{
		{Entity: "camera.front_door", Name: "Front door"},
		{Entity: "camera.deck", Name: "Deck"},
		{Entity: "camera.garage", Name: "Garage"},
	}
	if err := home.SetCameras(cams, false); err != nil {
		t.Fatal(err)
	}
	// Leave out any local camera the test host might expose and reorder the list so the test proves
	// stepping follows CameraOrder rather than the raw camera list.
	if err := home.SetCameraList(true, []string{"camera.garage", "camera.front_door", "camera.deck"}); err != nil {
		t.Fatal(err)
	}

	var shown []string
	oldShow := showCameraAlone
	showCameraAlone = func(entity string) { shown = append(shown, entity) }
	t.Cleanup(func() { showCameraAlone = oldShow })

	stepCameraView(home.CameraView{Entity: "camera.garage"}, +1)
	stepCameraView(home.CameraView{Entity: "camera.front_door"}, +1)
	stepCameraView(home.CameraView{Entity: "camera.deck"}, +1)
	stepCameraView(home.CameraView{Entity: "camera.garage"}, -1)

	want := []string{"camera.front_door", "camera.deck", "camera.garage", "camera.deck"}
	if len(shown) != len(want) {
		t.Fatalf("stepped to %v, want %v", shown, want)
	}
	for i := range want {
		if shown[i] != want[i] {
			t.Errorf("step %d: got %q, want %q (all %v)", i, shown[i], want[i], shown)
		}
	}

	shown = nil
	stepCameraView(home.CameraView{
		Entity:  "camera.garage",
		Caption: &home.Caption{ID: "1", Message: "Doorbell"},
	}, +1)
	stepCameraView(home.CameraView{
		Entity: home.GridEntity,
		Grid:   []home.GridCell{{Entity: "camera.garage"}, {Entity: "camera.deck"}},
	}, +1)
	if len(shown) != 0 {
		t.Errorf("captioned or grid view stepped to %v, want nothing", shown)
	}
}
