package skinpack

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	_ "image/png"
	"slices"
	"strings"
)

const (
	maxFileStemLen = 32
	maxImageSide   = 2560
	maxImagePixels = 2_304_000 // 1920 by 1200: more than any of our screens, and a decode a Spot can hold
)

// validateFiles checks that every file named by the pack exists, no extra files are included, all
// file names are valid, and every referenced image passes header checks before any full decode.
// The returned map holds the raw bytes of files that passed header validation.
func validateFiles(pack *Pack, files map[string][]byte) (map[string][]byte, []error) {
	var errs []error
	referenced := map[string]bool{}
	if pack.Card.Texture != "" {
		referenced[pack.Card.Texture] = true
	}
	if pack.Background.Image != "" {
		referenced[pack.Background.Image] = true
	}

	presentNames := make([]string, 0, len(files))
	for name := range files {
		presentNames = append(presentNames, name)
	}
	slices.Sort(presentNames)

	for _, name := range presentNames {
		if _, ok := validFileName(name); !ok {
			errs = append(errs, fmt.Errorf("file %q has an invalid name", name))
			continue
		}
		if !referenced[name] {
			errs = append(errs, fmt.Errorf("file %q is not referenced by the pack", name))
		}
	}

	refNames := make([]string, 0, len(referenced))
	for name := range referenced {
		refNames = append(refNames, name)
	}
	slices.Sort(refNames)

	validImages := map[string][]byte{}
	for _, name := range refNames {
		ext, ok := validFileName(name)
		if !ok {
			if _, exists := files[name]; !exists {
				errs = append(errs, fmt.Errorf("file %q has an invalid name", name))
			}
			continue
		}
		data, exists := files[name]
		if !exists {
			errs = append(errs, fmt.Errorf("file %q is referenced by the pack but missing", name))
			continue
		}
		if err := checkImageConfig(name, ext, data); err != nil {
			errs = append(errs, err)
			continue
		}
		validImages[name] = data
	}

	return validImages, errs
}

// validFileName reports whether name matches ^[a-z0-9_-]{1,32}\.(png|jpg|jpeg)$ and returns its
// extension when valid.
func validFileName(name string) (string, bool) {
	stem, ext, ok := strings.Cut(name, ".")
	if !ok || len(stem) < 1 || len(stem) > maxFileStemLen {
		return "", false
	}
	if ext != "png" && ext != "jpg" && ext != "jpeg" {
		return "", false
	}
	for i := 0; i < len(stem); i++ {
		c := stem[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return "", false
		}
	}
	return ext, true
}

// CheckFile checks one file of a pack as Parse will: its name, and its image header (format, sides
// and pixels), reading no pixels. It answers the image's width and height. An add-on's files come one
// at a time before the pack that names them (skin.file), and each is checked as it comes.
func CheckFile(name string, data []byte) (w, h int, err error) {
	ext, ok := validFileName(name)
	if !ok {
		return 0, 0, fmt.Errorf("file %q has an invalid name (lowercase letters, digits, - and _, at most %d, then .png, .jpg or .jpeg)", name, maxFileStemLen)
	}
	cfg, err := imageConfig(name, ext, data)
	if err != nil {
		return 0, 0, err
	}
	return cfg.Width, cfg.Height, nil
}

// CheckFileCost checks a file as CheckFile does and says what it takes in RAM decoded: four bytes a
// pixel, eight for a 16-bit PNG (Go decodes one to RGBA64 or NRGBA64), and never less than its own
// size.
func CheckFileCost(name string, data []byte) (int, error) {
	ext, ok := validFileName(name)
	if !ok {
		_, _, err := CheckFile(name, data)
		return 0, err
	}
	cfg, err := imageConfig(name, ext, data)
	if err != nil {
		return 0, err
	}
	bpp := 4
	switch cfg.ColorModel {
	case color.RGBA64Model, color.NRGBA64Model, color.Gray16Model, color.Alpha16Model:
		bpp = 8
	}
	return max(cfg.Width*cfg.Height*bpp, len(data)), nil
}

// checkImageConfig inspects only the image header so decompression bombs are rejected before any
// pixel allocation happens.
func checkImageConfig(name, ext string, data []byte) error {
	_, err := imageConfig(name, ext, data)
	return err
}

// imageConfig is the image's header, checked against the pack's limits.
func imageConfig(name, ext string, data []byte) (image.Config, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return cfg, fmt.Errorf("file %q: invalid image header: %w", name, err)
	}
	want := "png"
	if ext == "jpg" || ext == "jpeg" {
		want = "jpeg"
	}
	if format != want {
		return cfg, fmt.Errorf("file %q: image format is %q, expected %q for .%s", name, format, want, ext)
	}
	if cfg.Width < 1 || cfg.Width > maxImageSide || cfg.Height < 1 || cfg.Height > maxImageSide {
		return cfg, fmt.Errorf("file %q: image dimensions %dx%d exceed %dx%d limit",
			name, cfg.Width, cfg.Height, maxImageSide, maxImageSide)
	}
	if pixels := int64(cfg.Width) * int64(cfg.Height); pixels > maxImagePixels {
		return cfg, fmt.Errorf("file %q: image has %d pixels; at most %d allowed", name, pixels, maxImagePixels)
	}
	return cfg, nil
}

// decodeImage fully decodes an image whose header has already passed checkImageConfig.
func decodeImage(name string, data []byte) (image.Image, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("file %q: decoding image failed: %w", name, err)
	}
	b := img.Bounds()
	if b.Dx() < 1 || b.Dy() < 1 {
		return nil, fmt.Errorf("file %q: decoded image is empty", name)
	}
	return img, nil
}
