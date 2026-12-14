package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gen2brain/avif"

	"joyous-hub/catalog"
)

const frameW, frameH = 1600, 1200
const defaultCacheMax = 500 << 20 // 500 MB

// CropRect is a normalized (0–1) rectangle within the source image.
type CropRect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// ImageMeta holds persisted metadata for a stored image.
type ImageMeta struct {
	ID              string              `json:"id"`
	Name            string              `json:"name"`
	Size            int64               `json:"size"`
	Width           int                 `json:"width,omitempty"`
	Height          int                 `json:"height,omitempty"`
	Crops           map[string]CropRect `json:"crops,omitempty"`
	FlatRGB         bool                `json:"flat_rgb,omitempty"`     // calibration PNG: per-pixel snap, no Stucki/LAB
	ChromaBoost     *bool               `json:"chroma_boost,omitempty"` // nil = global color setting
	PeopleLikely    bool                `json:"people_likely,omitempty"`
	PeopleAnalyzed  bool                `json:"people_analyzed,omitempty"`
	PeopleDetectVer int                 `json:"people_detect_ver,omitempty"`
	Tags            []string            `json:"tags,omitempty"`
	// RotateOverride is an additional 0/90/180/270° clockwise correction applied after EXIF
	// orientation, for sources (e.g. Nixplay-imported photos, whose rotation lived only in the
	// exporting app's own database, never in EXIF) where EXIF alone doesn't produce the correct
	// orientation. See applyRotateOverride and (*ImageStore).PatchMeta.
	RotateOverride int `json:"rotate_override,omitempty"`
}

// ImageStore manages raw image storage and a bounded converted-bin cache.
type ImageStore struct {
	dir      string
	cat      *catalog.DB
	CacheMax int64 // max total bytes in cache dir; exported so tests can override
}

// NewImageStore creates an ImageStore rooted at dir.
func NewImageStore(dir string) *ImageStore {
	s, err := NewImageStoreE(dir)
	if err != nil {
		panic(err)
	}
	return s
}

// NewImageStoreE opens the SQLite catalog under dir.
func NewImageStoreE(dir string) (*ImageStore, error) {
	cat, err := catalog.Open(dir)
	if err != nil {
		return nil, err
	}
	s := &ImageStore{dir: dir, cat: cat, CacheMax: defaultCacheMax}
	if err := s.migrateCatalogFromJSON(); err != nil {
		cat.Close()
		return nil, err
	}
	return s, nil
}

func (s *ImageStore) colorPipeline() ColorPipeline { return standardColorPipeline() }

func (s *ImageStore) colorPipelineForMeta(meta ImageMeta) ColorPipeline {
	pipe := s.colorPipeline()
	if meta.ChromaBoost != nil {
		pipe.LABChromaEnabled = *meta.ChromaBoost
	}
	// TEMP A/B tokens: "[-map]", "[-quads]", "[-mix]" (any combination, e.g.
	// "[-map -mix]"); "[no gamut map]" is the older spelling of -map -quads.
	if i := strings.Index(meta.Name, "["); i >= 0 {
		tok := meta.Name[i:]
		pipe.TempNoGamutMap = strings.Contains(tok, "-map") || strings.Contains(tok, "no gamut map")
		pipe.TempNoQuads = strings.Contains(tok, "-quads") || strings.Contains(tok, "no gamut map")
		pipe.TempNoMix = strings.Contains(tok, "-mix")
		pipe.TempHueMap = strings.Contains(tok, "hue map")
		pipe.TempAlign = strings.Contains(tok, "align")
		pipe.TempBluePlus = strings.Contains(tok, "blue+")
		pipe.TempHeadroom = strings.Contains(tok, "headroom")
		pipe.TempTint = strings.Contains(tok, "tint")
		pipe.TempLinear = strings.Contains(tok, "linear")
	}
	return pipelineForPeople(pipe, meta.PeopleLikely)
}

func (s *ImageStore) colorPipelineForID(id string) ColorPipeline {
	meta, err := s.readMeta(id)
	if err != nil {
		return s.colorPipeline()
	}
	_ = s.ensurePeopleAnalyzed(&meta)
	return s.colorPipelineForMeta(meta)
}

// colorPipelineForMetaOverride is colorPipelineForMeta with a device's InkJoy ink
// palette substituted in, if override is non-nil (see Device.ColorOverride).
func (s *ImageStore) colorPipelineForMetaOverride(meta ImageMeta, override []PaletteRGB) ColorPipeline {
	pipe := s.colorPipelineForMeta(meta)
	if p, ok := paletteOverride6(override); ok {
		pipe.InkJoyDisplay = p
	}
	return pipe
}

const renderVersionFile = ".render-version"

// EnsureRenderVersion clears the render cache when it was filled by a build
// with a different renderVersion, then stamps it. It reports whether it
// cleared anything. A missing stamp counts as stale.
func (s *ImageStore) EnsureRenderVersion() (bool, error) {
	want := strconv.Itoa(renderVersion)
	stamp := filepath.Join(s.cacheDir(), renderVersionFile)
	if b, err := os.ReadFile(stamp); err == nil && strings.TrimSpace(string(b)) == want {
		return false, nil
	}
	if err := s.ClearBinCache(); err != nil {
		return false, err
	}
	if err := os.MkdirAll(s.cacheDir(), 0o755); err != nil {
		return true, err
	}
	return true, writeFileAtomic(stamp, []byte(want+"\n"), 0o644)
}

// ClearDeviceBinCache removes cached .bin renders for one device's palette
// override (both plain and overlay-tokened variants — see the "~dev-<suffix>"
// cache key in ServeBinOrientationForDevice / ServeBinOrientationOverlayForDevice),
// so a saved or reset calibration re-encodes on the next send instead of
// serving a render made under the old ink values.
func (s *ImageStore) ClearDeviceBinCache(deviceID string) error {
	suffix := "~dev-" + sanitizeCacheKey(deviceID)
	entries, err := os.ReadDir(s.cacheDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.Contains(e.Name(), suffix) {
			continue
		}
		_ = os.Remove(filepath.Join(s.cacheDir(), e.Name()))
	}
	return nil
}

// ClearBinCache removes converted .bin cache files (e.g. after color pipeline changes).
func (s *ImageStore) ClearBinCache() error {
	entries, err := os.ReadDir(s.cacheDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		_ = os.Remove(filepath.Join(s.cacheDir(), e.Name()))
	}
	return nil
}

func (s *ImageStore) rawDir() string   { return filepath.Join(s.dir, "images") }
func (s *ImageStore) cacheDir() string { return filepath.Join(s.dir, "cache") }
func (s *ImageStore) thumbDir() string { return filepath.Join(s.dir, "thumbs") }

// rawPath is the stored file for id (no extension — format derived from Name in meta).
func (s *ImageStore) rawPath(id string) string   { return filepath.Join(s.rawDir(), id) }
func (s *ImageStore) metaPath(id string) string  { return filepath.Join(s.rawDir(), id+".json") }
func (s *ImageStore) cachePath(id string) string { return filepath.Join(s.cacheDir(), id+".bin") }
func (s *ImageStore) thumbPath(id string) string { return filepath.Join(s.thumbDir(), id+".jpg") }

func (s *ImageStore) previewPath(id string) string {
	return filepath.Join(s.thumbDir(), id+"_preview.jpg")
}

// Store saves r as-is under a new ID and returns that ID.
func (s *ImageStore) Store(r io.Reader, name string) (string, error) {
	if err := os.MkdirAll(s.rawDir(), 0755); err != nil {
		return "", err
	}
	id := newID()
	data, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(s.rawPath(id), data, 0644); err != nil {
		return "", err
	}
	meta := ImageMeta{ID: id, Name: name, Size: int64(len(data)), FlatRGB: isFlatCalibrationName(name)}
	if w, h, err := imageDisplaySize(data, name); err == nil {
		meta.Width, meta.Height = w, h
	}
	if !meta.FlatRGB && !isStoredBin(name) {
		if img, err := decodeAnyImage(data); err == nil {
			meta.PeopleLikely = detectPeopleLikely(img)
			meta.PeopleAnalyzed = true
			meta.PeopleDetectVer = peopleDetectVersion
		}
	}
	if err := s.persistMeta(meta); err != nil {
		os.Remove(s.rawPath(id))
		return "", err
	}
	return id, nil
}

// ServeBin returns the .bin bytes for id, converting from the stored raw file if
// the cache is cold, then writing the result to cache and evicting if over CacheMax.
func (s *ImageStore) ServeBin(id string) ([]byte, error) {
	return s.ServeBinOrientation(id, false)
}

func (s *ImageStore) ServeBinOrientation(id string, portrait bool) ([]byte, error) {
	return s.ServeBinOrientationForDevice(id, portrait, nil, "", "", false)
}

// ServeBinOrientationForDevice is ServeBinOrientation with an optional per-device
// ink palette override (see Device.ColorOverride). Devices without an override
// (colorOverride == nil) share the plain image-keyed cache entry exactly as
// before; an override gets its own cache entry keyed by cacheKeySuffix (the
// device ID) so different devices' calibrations don't collide or overwrite
// each other's cached renders of the same image. nativeDims requests a
// native (swapped) panel-dimension encode for portrait content instead of
// the fixed frameW x frameH rotate-to-fit shape — see
// prepareInkJoyFrameFromRaw's own comment; bridge-only, always false from
// hub-compiled callers. transition is the device's refresh wipe ("" for the
// standard one, see Device.Transition).
func (s *ImageStore) ServeBinOrientationForDevice(id string, portrait bool, colorOverride []PaletteRGB, cacheKeySuffix, transition string, nativeDims bool) ([]byte, error) {
	transition = inkjoyTransition(transition)
	cacheFile := s.cachePath(id)
	if colorOverride != nil && cacheKeySuffix != "" {
		cacheFile = s.cachePath(id) + "~dev-" + sanitizeCacheKey(cacheKeySuffix)
	}
	if portrait {
		cacheFile += ".portrait"
	}
	// .native is its own suffix, not folded into .portrait, so a device
	// that becomes native-dims-eligible (or is rolled back) never risks
	// reading back a stale wrong-shape cache entry under the same key.
	if nativeDims {
		cacheFile += ".native"
	}
	// A pattern wipe overwrites the lo plane on every serve; only the
	// luminance wipe is baked in at encode time, so keep the two apart.
	if !isImageDerivedInkJoyWipe(transition) {
		cacheFile += ".wipe"
	}
	meta, _ := s.readMeta(id)
	// Calibration charts always re-encode so the fixed vertical-sweep wipe is applied.
	if !meta.FlatRGB && !isProgrammaticInkJoyCalibration(meta.Name) {
		if stored, err := os.ReadFile(cacheFile); err == nil {
			// Renders are stored as 10" IJI3 (LZ4); older raw entries still read.
			if bin, err := unwrapInkJoy10IJI3(stored); err == nil {
				s.applyWipeIfConverted(id, bin, transition)
				return bin, nil
			}
		}
	}

	// Cache miss — convert (or flat calibration refresh).
	bin, err := s.convertToBinOrientationForDevice(id, portrait, colorOverride, transition, nativeDims)
	if err != nil {
		return nil, err
	}

	// Write to cache (lossless LZ4 IJI3, about half the raw size) and enforce
	// the size limit. Native-dims grids aren't the 1600x1200 wire shape the
	// header would claim, so they stay raw.
	stored := bin
	if !nativeDims {
		if b, err := writeInkJoy10IJI3(bin); err == nil {
			stored = b
		}
	}
	os.MkdirAll(s.cacheDir(), 0755)
	writeFileAtomic(cacheFile, stored, 0644)
	s.evictCache()

	s.applyWipeIfConverted(id, bin, transition)
	return bin, nil
}

// sanitizeCacheKey keeps device-ID-derived cache filenames path-safe (device
// IDs are usually a bare MAC, but this guards against any separator characters).
func sanitizeCacheKey(s string) string {
	return strings.NewReplacer("/", "_", "\\", "_", "..", "_").Replace(s)
}

// inkjoyTransition resolves a device's 10" wipe; "" is the standard luminance wipe.
func inkjoyTransition(sel string) string {
	if sel == "" {
		return WipeLuminance
	}
	return normalizeInkJoyWipe(sel)
}

func (s *ImageStore) applyWipeIfConverted(id string, bin []byte, transition string) {
	meta, err := s.readMeta(id)
	if err != nil || isStoredBin(meta.Name) || meta.FlatRGB || isProgrammaticInkJoyCalibration(meta.Name) {
		return
	}
	if isImageDerivedInkJoyWipe(transition) {
		return
	}
	applyInkJoyWipe(bin, transition)
}

func isStoredBin(name string) bool {
	return strings.ToLower(filepath.Ext(name)) == ".bin"
}

// ServeBinHTTP writes the .bin bytes as an HTTP response.
func (s *ImageStore) ServeBinHTTP(w http.ResponseWriter, r *http.Request, id string) {
	s.ServeBinOrientationHTTP(w, r, id, false, "")
}

// ServeBinOrientationHTTP writes landscape or portrait-rotated .bin as an HTTP response.
func (s *ImageStore) ServeBinOrientationHTTP(w http.ResponseWriter, r *http.Request, id string, portrait bool, overlayToken string) {
	var bin []byte
	var err error
	if overlayToken != "" {
		bin, err = s.overlaidBin(id, overlayToken, portrait)
	} else {
		bin, err = s.ServeBinOrientation(id, portrait)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(bin)))
	w.Write(bin)
}

// ListImages returns metadata for all stored images in album display order.
func (s *ImageStore) ListImages() ([]ImageMeta, error) {
	return s.ListImagesQuery(catalog.AlbumAll, catalog.Filter{})
}

// ListImagesQuery returns images for an album with an optional filter.
func (s *ImageStore) ListImagesQuery(albumID string, f catalog.Filter) ([]ImageMeta, error) {
	if s.cat != nil {
		imgs, err := s.cat.ListFilteredImages(albumID, f)
		if err != nil {
			return nil, err
		}
		out := make([]ImageMeta, len(imgs))
		for i, img := range imgs {
			out[i] = catalogToMeta(img)
		}
		return out, nil
	}
	return s.listImagesLegacy()
}

func (s *ImageStore) listImagesLegacy() ([]ImageMeta, error) {
	entries, err := os.ReadDir(s.rawDir())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []ImageMeta
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.rawDir(), e.Name()))
		if err != nil {
			continue
		}
		var m ImageMeta
		if json.Unmarshal(data, &m) == nil {
			s.fillDimensions(&m)
			out = append(out, m)
		}
	}
	return out, nil
}

// SetCrop stores a crop rect for the given aspect ratio key (e.g. "4:3") and
// invalidates the thumbnail so it regenerates with the new crop applied.
func (s *ImageStore) SetCrop(id, format string, rect CropRect) error {
	meta, err := s.readMeta(id)
	if err != nil {
		return fmt.Errorf("image %s not found", id)
	}
	if meta.Crops == nil {
		meta.Crops = make(map[string]CropRect)
	}
	meta.Crops[format] = rect
	if err := s.persistMeta(meta); err != nil {
		return err
	}
	// Invalidate thumbnail so next ServeThumb regenerates with the new crop.
	os.Remove(s.thumbPath(id))
	return nil
}

// DeleteCrop removes one saved crop by format key and invalidates the thumbnail.
func (s *ImageStore) DeleteCrop(id, format string) error {
	meta, err := s.readMeta(id)
	if err != nil {
		return fmt.Errorf("image %s not found", id)
	}
	if meta.Crops != nil {
		delete(meta.Crops, format)
	}
	if err := s.persistMeta(meta); err != nil {
		return err
	}
	os.Remove(s.thumbPath(id))
	return nil
}

// GetCrops returns all stored crop rects for an image.
func (s *ImageStore) GetCrops(id string) (map[string]CropRect, error) {
	meta, err := s.readMeta(id)
	if err != nil {
		return nil, fmt.Errorf("image %s not found", id)
	}
	if meta.Crops == nil {
		return map[string]CropRect{}, nil
	}
	return meta.Crops, nil
}

func cropForFormat(crops map[string]CropRect, format string) (CropRect, bool) {
	if crops == nil || format == "" {
		return CropRect{}, false
	}
	r, ok := crops[format]
	if !ok || r.W <= 0 || r.H <= 0 {
		return CropRect{}, false
	}
	return r, true
}

// Rename updates the display name in image metadata (raw file on disk is unchanged).
func (s *ImageStore) Rename(id, name string) (ImageMeta, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return ImageMeta{}, fmt.Errorf("name required")
	}
	return s.PatchMeta(id, &name, "", nil, nil)
}

// PatchMeta updates display name, chroma override, tags, and/or rotation override.
// chromaMode is "", "global", "on", or "off"; empty string leaves chroma unchanged.
// tags non-nil replaces the image tag set. rotateOverride, if non-nil, must be a multiple of 90.
func (s *ImageStore) PatchMeta(id string, name *string, chromaMode string, tags *[]string, rotateOverride *int) (ImageMeta, error) {
	meta, err := s.readMeta(id)
	if err != nil {
		return ImageMeta{}, err
	}
	if err := s.ensurePeopleAnalyzed(&meta); err != nil {
		return ImageMeta{}, err
	}
	changed := false
	if name != nil {
		n := strings.TrimSpace(*name)
		if n == "" {
			return ImageMeta{}, fmt.Errorf("name required")
		}
		if meta.Name != n {
			meta.Name = n
			changed = true
		}
	}
	switch chromaMode {
	case "global":
		if meta.ChromaBoost != nil {
			meta.ChromaBoost = nil
			changed = true
		}
	case "on":
		v := true
		if meta.ChromaBoost == nil || !*meta.ChromaBoost {
			meta.ChromaBoost = &v
			changed = true
		}
	case "off":
		v := false
		if meta.ChromaBoost == nil || *meta.ChromaBoost {
			meta.ChromaBoost = &v
			changed = true
		}
	}
	if tags != nil {
		meta.Tags = *tags
		changed = true
	}
	rotateChanged := false
	if rotateOverride != nil {
		norm, err := normalizeRotateDegrees(*rotateOverride)
		if err != nil {
			return ImageMeta{}, err
		}
		if norm != meta.RotateOverride {
			// A net quarter-turn (90 or 270) swaps which dimension is "width" — keep the
			// stored size in sync so crop UIs and album-grid aspect ratios stay correct.
			if (norm%180 != 0) != (meta.RotateOverride%180 != 0) {
				meta.Width, meta.Height = meta.Height, meta.Width
			}
			meta.RotateOverride = norm
			changed = true
			rotateChanged = true
		}
	}
	if !changed {
		return meta, nil
	}
	if err := s.persistMeta(meta); err != nil {
		return ImageMeta{}, err
	}
	s.evictBinCacheForImage(id)
	if rotateChanged {
		os.Remove(s.thumbPath(id))
		os.Remove(s.previewPath(id))
	}
	return meta, nil
}

func (s *ImageStore) ensurePeopleAnalyzed(meta *ImageMeta) error {
	if meta.FlatRGB || isStoredBin(meta.Name) {
		return nil
	}
	if meta.PeopleAnalyzed && meta.PeopleDetectVer >= peopleDetectVersion {
		return nil
	}
	oldLikely := meta.PeopleLikely
	raw, err := os.ReadFile(s.rawPath(meta.ID))
	if err != nil {
		return nil
	}
	img, err := decodeAnyImage(raw)
	if err != nil {
		meta.PeopleAnalyzed = true
		meta.PeopleDetectVer = peopleDetectVersion
		return nil
	}
	meta.PeopleLikely = detectPeopleLikely(img)
	meta.PeopleAnalyzed = true
	meta.PeopleDetectVer = peopleDetectVersion
	if err := s.persistMeta(*meta); err != nil {
		return err
	}
	if oldLikely != meta.PeopleLikely {
		s.evictBinCacheForImage(meta.ID)
	}
	return nil
}

// GetMeta returns metadata for one image, backfilling people detection when needed.
func (s *ImageStore) GetMeta(id string) (ImageMeta, error) {
	meta, err := s.readMeta(id)
	if err != nil {
		return meta, err
	}
	if err := s.ensurePeopleAnalyzed(&meta); err != nil {
		return ImageMeta{}, err
	}
	return meta, nil
}

func (s *ImageStore) evictBinCacheForImage(id string) {
	os.Remove(s.cachePath(id))
	os.Remove(s.cachePath(id) + ".portrait")
	s.evictOverlayCacheForImage(id)
}

func (s *ImageStore) evictOverlayCacheForImage(id string) {
	entries, err := os.ReadDir(s.cacheDir())
	if err != nil {
		return
	}
	prefix := id + "~"
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) {
			_ = os.Remove(filepath.Join(s.cacheDir(), e.Name()))
		}
	}
}

// DeleteImage removes the stored raw file, its metadata, bin cache, and all thumb files.
func (s *ImageStore) DeleteImage(id string) error {
	if s.cat != nil {
		_ = s.cat.DeleteImage(id)
	}
	os.Remove(s.rawPath(id))
	os.Remove(s.metaPath(id))
	os.Remove(s.cachePath(id))
	os.Remove(s.thumbPath(id))
	os.Remove(s.previewPath(id))
	return nil
}

// MoveAlbumImage inserts id immediately before targetID in an album.
func (s *ImageStore) MoveAlbumImage(albumID, id, targetID string) error {
	if s.cat == nil {
		return fmt.Errorf("catalog not available")
	}
	if albumID == "" {
		albumID = catalog.AlbumAll
	}
	return s.cat.MoveInAlbum(albumID, id, targetID)
}

const thumbW, thumbH = 320, 240
const previewMaxW, previewMaxH = 1600, 1200
const inkjoyDisplayPreviewScale = 0.5

// ServeThumb returns a JPEG thumbnail for the image, generating and caching it on first call.
func (s *ImageStore) ServeThumb(id string) ([]byte, error) {
	if data, err := os.ReadFile(s.thumbPath(id)); err == nil {
		return data, nil
	}
	return s.generateThumb(id)
}

// ServeThumbHTTP writes the JPEG thumbnail as an HTTP response.
func (s *ImageStore) ServeThumbHTTP(w http.ResponseWriter, r *http.Request, id string) {
	path := s.thumbPath(id)
	if _, err := os.Stat(path); err != nil {
		if _, genErr := s.generateThumb(id); genErr != nil {
			http.Error(w, genErr.Error(), http.StatusNotFound)
			return
		}
	}
	serveJPEGFile(w, r, path)
}

// ServePreview returns the image as a browser-displayable JPEG (for the crop editor).
// Result is cached in the thumbs dir alongside thumbnails.
func (s *ImageStore) ServePreview(id string) ([]byte, error) {
	path := s.previewPath(id)
	if data, err := os.ReadFile(path); err == nil {
		return data, nil
	}
	return s.generatePreview(id, path)
}

// ServePreviewHTTP writes the preview JPEG as an HTTP response.
func (s *ImageStore) ServePreviewHTTP(w http.ResponseWriter, r *http.Request, id string) {
	path := s.previewPath(id)
	if _, err := os.Stat(path); err != nil {
		if _, genErr := s.generatePreview(id, path); genErr != nil {
			http.Error(w, genErr.Error(), http.StatusNotFound)
			return
		}
	}
	serveJPEGFile(w, r, path)
}

// ServeOriginalHTTP serves the stored upload bytes with the original filename.
func (s *ImageStore) ServeOriginalHTTP(w http.ResponseWriter, r *http.Request, id string) {
	meta, err := s.readMeta(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	data, err := os.ReadFile(s.rawPath(id))
	if err != nil {
		http.Error(w, "raw file missing", http.StatusNotFound)
		return
	}
	filename := downloadFilename(meta)
	ctype := mime.TypeByExtension(strings.ToLower(filepath.Ext(filename)))
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", contentDispositionAttachment(filename))
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
	w.Write(data)
}

func downloadFilename(meta ImageMeta) string {
	name := strings.TrimSpace(meta.Name)
	if name == "" {
		name = meta.ID
	}
	name = filepath.Base(name)
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == '"' || r == '\\' {
			return -1
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." {
		return meta.ID
	}
	return name
}

func contentDispositionAttachment(filename string) string {
	ascii := strings.Map(func(r rune) rune {
		if r >= 0x20 && r <= 0x7e && r != '"' && r != '\\' {
			return r
		}
		return '_'
	}, filename)
	if ascii == "" {
		ascii = "download"
	}
	return fmt.Sprintf(`attachment; filename="%s"`, ascii)
}

func jpegFileInfo(path string) (etag string, mod time.Time, ok bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", time.Time{}, false
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d:%d", fi.Size(), fi.ModTime().UnixNano())))
	return hex.EncodeToString(sum[:8]), fi.ModTime(), true
}

func cacheNotModified(r *http.Request, etag string, mod time.Time) bool {
	if inm := r.Header.Get("If-None-Match"); inm != "" {
		for _, part := range strings.Split(inm, ",") {
			part = strings.TrimSpace(part)
			if part == `"`+etag+`"` || part == `W/"`+etag+`"` {
				return true
			}
		}
		return false
	}
	if mod.IsZero() {
		return false
	}
	if ims := r.Header.Get("If-Modified-Since"); ims != "" {
		if t, err := http.ParseTime(ims); err == nil {
			return !mod.Truncate(time.Second).After(t)
		}
	}
	return false
}

func serveJPEGFile(w http.ResponseWriter, r *http.Request, path string) {
	etag, mod, ok := jpegFileInfo(path)
	if !ok {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if cacheNotModified(r, etag, mod) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("ETag", `"`+etag+`"`)
	w.Header().Set("Last-Modified", mod.UTC().Format(http.TimeFormat))
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(data)
}

func (s *ImageStore) generatePreview(id, cachePath string) ([]byte, error) {
	meta, err := s.readMeta(id)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(s.rawPath(id))
	if err != nil {
		return nil, fmt.Errorf("raw file missing for %s", id)
	}

	var img image.Image
	if strings.ToLower(filepath.Ext(meta.Name)) == ".bin" {
		if len(raw) != frameW*frameH*2 {
			return nil, fmt.Errorf("bin size invalid")
		}
		hi, _ := FromBin(raw, frameW, frameH)
		img = renderHiToImage(hi, s.colorPipeline().InkJoyDisplay)
	} else {
		img, err = decodeAnyImage(raw)
		if err != nil {
			return nil, err
		}
		img = applyRotateOverride(img, meta.RotateOverride)
	}

	// Scale to fit within previewMaxW × previewMaxH, preserving aspect ratio.
	b := img.Bounds()
	pw, ph := previewMaxW, previewMaxH
	if b.Dx() <= pw && b.Dy() <= ph {
		pw, ph = b.Dx(), b.Dy() // already fits, no scale up
	} else {
		scaleX := float64(pw) / float64(b.Dx())
		scaleY := float64(ph) / float64(b.Dy())
		scale := scaleX
		if scaleY < scale {
			scale = scaleY
		}
		pw = int(float64(b.Dx()) * scale)
		ph = int(float64(b.Dy()) * scale)
	}
	img = resizeTo(img, pw, ph)

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 88}); err != nil {
		return nil, err
	}
	data := buf.Bytes()
	os.MkdirAll(s.thumbDir(), 0755)
	os.WriteFile(cachePath, data, 0644)
	return data, nil
}

func (s *ImageStore) generateThumb(id string) ([]byte, error) {
	meta, err := s.readMeta(id)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(s.rawPath(id))
	if err != nil {
		return nil, fmt.Errorf("raw file missing for %s", id)
	}

	var img image.Image
	ext := strings.ToLower(filepath.Ext(meta.Name))
	if ext == ".bin" {
		if len(raw) != frameW*frameH*2 {
			return nil, fmt.Errorf("bin size %d invalid", len(raw))
		}
		hi, _ := FromBin(raw, frameW, frameH)
		img = renderHiToImage(hi, s.colorPipeline().InkJoyDisplay)
	} else {
		img, err = decodeAnyImage(raw)
		if err != nil {
			return nil, err
		}
		img = applyRotateOverride(img, meta.RotateOverride)
	}

	// Apply the largest-area stored crop to the thumbnail.
	if rect, ok := largestCrop(meta.Crops); ok {
		img = applyCrop(img, rect)
	}

	thumb := resizeToFit(img, thumbW, thumbH)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, thumb, &jpeg.Options{Quality: 82}); err != nil {
		return nil, err
	}
	data := buf.Bytes()
	os.MkdirAll(s.thumbDir(), 0755)
	os.WriteFile(s.thumbPath(id), data, 0644)
	return data, nil
}

// largestCrop returns the crop rect with the greatest normalised area (w×h).
// On a tie it prefers landscape (w≥h). Returns ok=false when the map is empty.
func largestCrop(crops map[string]CropRect) (CropRect, bool) {
	var best CropRect
	var bestArea float64
	found := false
	for _, r := range crops {
		area := r.W * r.H
		if !found || area > bestArea || (area == bestArea && r.W >= r.H) {
			best = r
			bestArea = area
			found = true
		}
	}
	return best, found
}

// resizeToFit scales img to fit within maxW×maxH, preserving aspect ratio.
func resizeToFit(img image.Image, maxW, maxH int) image.Image {
	b := img.Bounds()
	iw, ih := b.Dx(), b.Dy()
	if iw == 0 || ih == 0 {
		return img
	}
	scaleX := float64(maxW) / float64(iw)
	scaleY := float64(maxH) / float64(ih)
	scale := scaleX
	if scaleY < scale {
		scale = scaleY
	}
	w := int(float64(iw)*scale + 0.5)
	h := int(float64(ih)*scale + 0.5)
	if w > maxW {
		w = maxW
	}
	if h > maxH {
		h = maxH
	}
	return resizeTo(img, w, h)
}

// decodeBinToImage renders a frame .bin to an image. When portrait is true,
// rotates 90° CW so preview matches upright content (inverse of encode --portrait).
func decodeBinToImage(bin []byte, portrait bool, display [6][3]float64) (image.Image, error) {
	if len(bin) != frameW*frameH*2 {
		return nil, fmt.Errorf("bin size %d != %d (expected %dx%dx2)", len(bin), frameW*frameH*2, frameW, frameH)
	}
	hi, _ := FromBin(bin, frameW, frameH)
	img := renderHiToImage(hi, display)
	if portrait {
		img = rotate90(img)
	}
	return img, nil
}

func (s *ImageStore) decodeBinToImage(bin []byte, portrait bool) (image.Image, error) {
	return decodeBinToImage(bin, portrait, s.colorPipeline().InkJoyDisplay)
}

func binToDisplayPreviewJPEG(bin []byte, portrait bool, display [6][3]float64) ([]byte, error) {
	img, err := decodeBinToImage(bin, portrait, display)
	if err != nil {
		return nil, err
	}
	preview := scaleInkJoyDisplayPreview(img)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, preview, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// scaleInkJoyDisplayPreview halves dithered frame previews with bilinear filtering
// so 2×2 ink patterns blend toward their local average color.
func scaleInkJoyDisplayPreview(img image.Image) image.Image {
	b := img.Bounds()
	w := int(float64(b.Dx())*inkjoyDisplayPreviewScale + 0.5)
	h := int(float64(b.Dy())*inkjoyDisplayPreviewScale + 0.5)
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	return resizeBilinear(img, w, h)
}

// ServeInkJoyFramePreviewHTTP renders the cached send .bin at half resolution for hub UI preview.
func (s *ImageStore) ServeInkJoyFramePreviewHTTP(w http.ResponseWriter, r *http.Request, id string, portrait bool, overlayToken string) {
	jpeg, err := s.framePreviewJPEG(id, portrait, overlayToken)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(jpeg)
}

// renderHiToImage converts hi-byte grid to an RGBA image using the P2 display palette.
func renderHiToImage(hi [][]byte, display [6][3]float64) image.Image {
	h := len(hi)
	if h == 0 {
		return image.NewRGBA(image.Rect(0, 0, 0, 0))
	}
	w := len(hi[0])
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y, row := range hi {
		for x, hb := range row {
			idx, ok := hiByteToIdx[hb]
			if !ok {
				idx = 0
			}
			c := display[idx]
			dst.Set(x, y, color.RGBA{uint8(c[0]), uint8(c[1]), uint8(c[2]), 255})
		}
	}
	return dst
}

// resizeBilinear scales img using bilinear interpolation (center-sampled).
func resizeBilinear(img image.Image, w, h int) image.Image {
	b := img.Bounds()
	if b.Dx() == w && b.Dy() == h {
		return img
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	srcW, srcH := b.Dx(), b.Dy()
	scaleX := float64(srcW) / float64(w)
	scaleY := float64(srcH) / float64(h)
	minX, minY := b.Min.X, b.Min.Y
	maxX, maxY := b.Max.X-1, b.Max.Y-1

	for dy := range h {
		sy := (float64(dy)+0.5)*scaleY - 0.5 + float64(minY)
		y0 := int(math.Floor(sy))
		y1 := y0 + 1
		fy := sy - float64(y0)
		if y0 < minY {
			y0 = minY
			y1 = minY
			fy = 0
		} else if y1 > maxY {
			y1 = maxY
			fy = 1
			if y0 > maxY {
				y0 = maxY
				fy = 0
			}
		}
		for dx := range w {
			sx := (float64(dx)+0.5)*scaleX - 0.5 + float64(minX)
			x0 := int(math.Floor(sx))
			x1 := x0 + 1
			fx := sx - float64(x0)
			if x0 < minX {
				x0 = minX
				x1 = minX
				fx = 0
			} else if x1 > maxX {
				x1 = maxX
				fx = 1
				if x0 > maxX {
					x0 = maxX
					fx = 0
				}
			}
			dst.Set(dx, dy, bilinearSample(img, x0, y0, x1, y1, fx, fy))
		}
	}
	return dst
}

func bilinearSample(img image.Image, x0, y0, x1, y1 int, fx, fy float64) color.RGBA {
	c00 := colorRGBA8(img.At(x0, y0))
	c10 := colorRGBA8(img.At(x1, y0))
	c01 := colorRGBA8(img.At(x0, y1))
	c11 := colorRGBA8(img.At(x1, y1))
	lerp := func(a, b uint8, t float64) uint8 {
		return uint8(float64(a)*(1-t) + float64(b)*t + 0.5)
	}
	topR := lerp(c00.R, c10.R, fx)
	topG := lerp(c00.G, c10.G, fx)
	topB := lerp(c00.B, c10.B, fx)
	botR := lerp(c01.R, c11.R, fx)
	botG := lerp(c01.G, c11.G, fx)
	botB := lerp(c01.B, c11.B, fx)
	return color.RGBA{
		R: lerp(topR, botR, fy),
		G: lerp(topG, botG, fy),
		B: lerp(topB, botB, fy),
		A: 255,
	}
}

func colorRGBA8(c color.Color) color.RGBA {
	r, g, b, a := c.RGBA()
	return color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), uint8(a >> 8)}
}

// resizeTo scales img to the given dimensions using nearest-neighbour.
// resizeTo resamples with a Catmull-Rom (bicubic) kernel, which x/image/draw
// widens when shrinking so downscales average instead of dropping pixels.
// Every panel path uses it: nearest-neighbour stair-stepped curves on
// enlargements and aliased fine detail (hair, foliage, railings) on
// reductions, which sharpening then exaggerated. Calibration charts are made
// at the panel's native size, so they are returned untouched.
func resizeTo(img image.Image, w, h int) image.Image {
	b := img.Bounds()
	if b.Dx() == w && b.Dy() == h {
		return img
	}
	return resizeCatmullRom(img, w, h)
}

// ── conversion ───────────────────────────────────────────────────────────────

func (s *ImageStore) readMeta(id string) (ImageMeta, error) {
	if s.cat != nil {
		img, err := s.cat.GetImage(id)
		if err == nil {
			return catalogToMeta(img), nil
		}
	}
	var meta ImageMeta
	data, err := os.ReadFile(s.metaPath(id))
	if err != nil {
		return meta, fmt.Errorf("image %s not found", id)
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return meta, fmt.Errorf("corrupt metadata for %s", id)
	}
	return meta, nil
}

func (s *ImageStore) convertToBinOrientation(id string, portrait bool) ([]byte, error) {
	return s.convertToBinOrientationForDevice(id, portrait, nil, "", false)
}

func (s *ImageStore) convertToBinOrientationForDevice(id string, portrait bool, colorOverride []PaletteRGB, transition string, nativeDims bool) ([]byte, error) {
	meta, err := s.readMeta(id)
	if err != nil {
		return nil, err
	}
	if bin, ok, err := programmaticInkJoyCalibrationBin(meta.Name, portrait); ok {
		return bin, err
	}
	// A stored .bin is already in device format — pass it through byte-exact
	// (both hi ink code and lo sub-level). Decoding it to RGBA and re-encoding
	// would discard the lo plane and overwrite it with the wipe grid, mutating
	// pre-rendered/calibration bins. (Overlay compositing uses its own path.)
	if isStoredBin(meta.Name) {
		raw, err := os.ReadFile(s.rawPath(id))
		if err != nil {
			return nil, err
		}
		return convertBin(raw)
	}
	rgba, flatRGB, err := s.prepareInkJoyFrameRGBA(id, portrait, nativeDims)
	if err != nil {
		return nil, err
	}
	wipe := flatCalibrationWipeGrid(meta.Name)
	return encodeInkJoyBinFromRGBA(rgba, flatRGB, s.colorPipelineForMetaOverride(meta, colorOverride), wipe, inkjoyTransition(transition))
}

// overlaidBin returns the composited 10" .bin for an overlay token: the play
// file a frame downloaded (<data>/inkjoy/<mac>/<id>~<token>[-p].bin, the
// newest if several frames got it), else a composite older builds cached in
// the hub cache. Composites aren't cached here any more (see
// ServeBinOrientationOverlayForDevice).
func (s *ImageStore) overlaidBin(id, token string, portrait bool) ([]byte, error) {
	name := imageBinFilename(id, token, portrait)
	if strings.ContainsAny(name, `*?[]\/`) {
		return nil, fmt.Errorf("bad image name %q", name)
	}
	matches, _ := filepath.Glob(filepath.Join(s.dir, "inkjoy", "*", name))
	var newest string
	var newestMod time.Time
	for _, m := range matches {
		if info, err := os.Stat(m); err == nil && info.ModTime().After(newestMod) {
			newest, newestMod = m, info.ModTime()
		}
	}
	if newest != "" {
		if b, err := os.ReadFile(newest); err == nil {
			if bin, err := unwrapInkJoy10IJI3(b); err == nil && len(bin) == frameW*frameH*2 {
				return bin, nil
			}
		}
	}
	return os.ReadFile(s.overlayCacheFile(id, token, portrait))
}

// overlayCompositeName matches the per-overlay composites older builds cached
// ({id}~{token}.bin...); clean renders are {id}.bin... and 28.5" grids
// {id}.ij28-...
var overlayCompositeName = regexp.MustCompile(`^[0-9a-f]{16}~`)

// RemoveOverlayComposites deletes the per-overlay composites older builds kept
// in the hub cache (one 3.84 MB render per photo x weather), returning how
// many it removed. Composites are now stamped at send time.
func (s *ImageStore) RemoveOverlayComposites() (int, error) {
	entries, err := os.ReadDir(s.cacheDir())
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() && overlayCompositeName.MatchString(e.Name()) {
			if err := os.Remove(filepath.Join(s.cacheDir(), e.Name())); err == nil {
				n++
			}
		}
	}
	return n, nil
}

func (s *ImageStore) overlayCacheFile(id, token string, portrait bool) string {
	base := filepath.Join(s.cacheDir(), id+"~"+token+".bin")
	if portrait {
		return base + ".portrait"
	}
	return base
}

type overlayFrameMutator func(img image.Image, flatRGB bool) (image.Image, error)

// ServeBinOrientationOverlay converts the album image, applies mutate, caches under token.
func (s *ImageStore) ServeBinOrientationOverlay(id string, portrait bool, token string, mutate overlayFrameMutator) ([]byte, error) {
	return s.ServeBinOrientationOverlayForDevice(id, portrait, token, mutate, nil, "", "", false)
}

// ServeBinOrientationOverlayForDevice is ServeBinOrientationOverlay with an
// optional per-device ink palette override — see ServeBinOrientationForDevice.
// nativeDims — see ServeBinOrientationForDevice's own comment.
//
// Like the 28.5" (serveInkJoy28IJI3), the overlay doesn't re-dither: it is
// stamped as black/white ink onto the cached clean render, whose transition
// plane it keeps, so a new date or weather costs no dither and nothing per
// overlay is cached here (the bridge's play file is the composited copy).
// token only names the composite for callers; it isn't a cache key any more.
func (s *ImageStore) ServeBinOrientationOverlayForDevice(id string, portrait bool, token string, mutate overlayFrameMutator, colorOverride []PaletteRGB, cacheKeySuffix, transition string, nativeDims bool) ([]byte, error) {
	transition = inkjoyTransition(transition)
	meta, err := s.readMeta(id)
	if err != nil {
		return nil, err
	}
	clean, err := s.ServeBinOrientationForDevice(id, portrait, colorOverride, cacheKeySuffix, transition, nativeDims)
	if err != nil || nativeDims {
		// Native-dims frames (our clones) draw the overlay on-device, so the
		// bridge never asks for both; the grid isn't the wire shape anyway.
		return clean, err
	}
	pal := s.colorPipelineForMetaOverride(meta, colorOverride).InkJoyDisplay
	return stampOverlayOnBin(clean, pal[:], meta.FlatRGB, mutate)
}

// stampOverlayOnBin draws mutate's overlay onto a 10"-layout .bin (any w x h
// with w*h*2 bytes is taken as the 1600x1200 wire shape) as black/white ink,
// keeping every other pixel's ink and every pixel's transition byte.
func stampOverlayOnBin(bin []byte, pal [][3]float64, flatRGB bool, mutate overlayFrameMutator) ([]byte, error) {
	if len(bin) != frameW*frameH*2 {
		return nil, fmt.Errorf("overlay: .bin is %d bytes, want %d", len(bin), frameW*frameH*2)
	}
	hi, lo := FromBin(bin, frameW, frameH)
	idx := make([][]byte, len(hi))
	for y, row := range hi {
		idx[y] = make([]byte, len(row))
		for x, hb := range row {
			i, ok := hiByteToIdx[hb]
			if !ok {
				i = 1 // unknown code shows as white (renderHiToImage uses 0; either is a guess)
			}
			idx[y][x] = byte(i)
		}
	}
	overlaid, err := mutate(inkjoyIndicesToDisplayRGBA(idx, pal), flatRGB)
	if err != nil {
		return nil, err
	}
	stamped := stampOverlayInks(idx, overlaid, pal)
	out := ToBin(indicesToHi(stamped), lo)
	// Keep unknown hi codes byte-exact where the overlay left them alone.
	for y, row := range hi {
		for x, hb := range row {
			if _, ok := hiByteToIdx[hb]; !ok && stamped[y][x] == idx[y][x] {
				out[((frameH-1-y)*frameW+x)*2] = hb
			}
		}
	}
	return out, nil
}

func (s *ImageStore) prepareInkJoyFrameRGBA(id string, portrait bool, nativeDims bool) (image.Image, bool, error) {
	meta, err := s.readMeta(id)
	if err != nil {
		return nil, false, err
	}
	raw, err := os.ReadFile(s.rawPath(id))
	if err != nil {
		return nil, false, fmt.Errorf("raw file missing for %s", id)
	}
	ext := strings.ToLower(filepath.Ext(meta.Name))
	if ext == ".bin" {
		bin, err := convertBin(raw)
		if err != nil {
			return nil, false, err
		}
		img, err := s.decodeBinToImage(bin, portrait)
		return img, meta.FlatRGB, err
	}
	cropKey := "4:3"
	if portrait {
		cropKey = "3:4"
	}
	img, _, err := prepareInkJoyFrameFromRaw(raw, meta.Crops[cropKey], portrait, meta.RotateOverride, nativeDims)
	return img, meta.FlatRGB, err
}

// prepareInkJoyFrameFromRaw crops and sizes a source image for InkJoy
// delivery. nativeDims (only ever true for our own Seeed/GooDisplay clones,
// see inkjoybridge.LocalOnlyHardware + InkJoyNativeDimsProtocolT, decided
// bridge-side and threaded down as a plain bool) requests sizing straight
// to the swapped native panel dimensions for portrait content instead of
// rotating into the fixed frameW x frameH landscape wire shape — mirrors
// prepareSamsungFrameRGBA's tw,th pattern (overlay_handlers.go). This
// function itself stays hardware-agnostic; nativeDims is just a bool it
// was handed.
func prepareInkJoyFrameFromRaw(raw []byte, crop CropRect, portrait bool, rotateOverride int, nativeDims bool) (image.Image, bool, error) {
	img, err := decodeAnyImage(raw)
	if err != nil {
		return nil, false, err
	}
	img = applyRotateOverride(img, rotateOverride)
	if crop.W > 0 && crop.H > 0 {
		img = applyCrop(img, crop)
	}
	if portrait {
		if nativeDims {
			img = resizeTo(img, frameH, frameW) // swapped native dims, no rotate
		} else {
			img = rotate90CCW(img)
			img = resizeToFrame(img)
		}
	} else {
		img = resizeToFrame(img)
	}
	return img, false, nil
}

func encodeInkJoyBinFromRGBA(img image.Image, flatRGB bool, pipe ColorPipeline, flatWipe [][]byte, wipeSelection string) ([]byte, error) {
	var hi, lo [][]byte
	if flatRGB {
		if flatWipe == nil {
			flatWipe = calibrationWipeGrid()
		}
		hi, lo = snapToPaletteWithWipe(img, flatWipe)
	} else {
		indices := StuckiTwoPalette(img, pipe.InkJoyDisplay[:], pipe, flatRGB, stuckiOptionsInkJoy(pipe))
		hi = indicesToHi(indices)
		lo = resolveWipeGridForEncode(img, wipeSelection)
	}
	return ToBin(hi, lo), nil
}

func (s *ImageStore) framePreviewJPEG(id string, portrait bool, overlayToken string) ([]byte, error) {
	var bin []byte
	var err error
	if overlayToken != "" {
		bin, err = s.overlaidBin(id, overlayToken, portrait)
	} else {
		bin, err = s.ServeBinOrientation(id, portrait)
	}
	if err != nil {
		return nil, err
	}
	img, err := s.decodeBinToImage(bin, portrait)
	if err != nil {
		return nil, err
	}
	preview := scaleInkJoyDisplayPreview(img)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, preview, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func isFlatCalibrationName(name string) bool {
	if isProgrammaticInkJoyCalibration(name) {
		return false
	}
	lower := strings.ToLower(name)
	return strings.Contains(lower, "color-guesses") || strings.Contains(lower, "color-primaries")
}

func convertBin(raw []byte) ([]byte, error) {
	if len(raw) != frameW*frameH*2 {
		return nil, fmt.Errorf("bin size %d != %d (expected %dx%dx2)", len(raw), frameW*frameH*2, frameW, frameH)
	}
	return raw, nil
}

func convertImageWithCrop(raw []byte, crop CropRect, portrait bool, flatRGB bool) ([]byte, error) {
	img, _, err := prepareInkJoyFrameFromRaw(raw, crop, portrait, 0, false)
	if err != nil {
		return nil, err
	}
	var wipe [][]byte
	if flatRGB {
		wipe = calibrationWipeGrid()
	}
	return encodeInkJoyBinFromRGBA(img, flatRGB, standardColorPipeline(), wipe, DefaultInkJoyWipe)
}

// applyCrop extracts the crop rect (normalized 0–1) from img.
func applyCrop(img image.Image, crop CropRect) image.Image {
	b := img.Bounds()
	fw, fh := float64(b.Dx()), float64(b.Dy())
	x0 := b.Min.X + int(crop.X*fw)
	y0 := b.Min.Y + int(crop.Y*fh)
	x1 := b.Min.X + int((crop.X+crop.W)*fw)
	y1 := b.Min.Y + int((crop.Y+crop.H)*fh)
	if x1 > b.Max.X {
		x1 = b.Max.X
	}
	if y1 > b.Max.Y {
		y1 = b.Max.Y
	}
	type subImager interface {
		SubImage(image.Rectangle) image.Image
	}
	if si, ok := img.(subImager); ok {
		return si.SubImage(image.Rect(x0, y0, x1, y1))
	}
	dst := image.NewRGBA(image.Rect(0, 0, x1-x0, y1-y0))
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			dst.Set(x-x0, y-y0, img.At(x, y))
		}
	}
	return dst
}

// ── cache eviction ────────────────────────────────────────────────────────────

type cacheEntry struct {
	path  string
	size  int64
	mtime int64
}

func (s *ImageStore) evictCache() {
	entries, err := os.ReadDir(s.cacheDir())
	if err != nil {
		return
	}

	var files []cacheEntry
	var total int64
	for _, e := range entries {
		if e.Name() == renderVersionFile {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, cacheEntry{
			path:  filepath.Join(s.cacheDir(), e.Name()),
			size:  fi.Size(),
			mtime: fi.ModTime().UnixNano(),
		})
		total += fi.Size()
	}

	if total <= s.CacheMax {
		return
	}

	// Remove oldest first.
	sort.Slice(files, func(i, j int) bool { return files[i].mtime < files[j].mtime })
	for _, f := range files {
		if total <= s.CacheMax {
			break
		}
		os.Remove(f.path)
		total -= f.size
	}
}

// ── helpers ───────────────────────────────────────────────────────────────────

func decodeAnyImage(data []byte) (image.Image, error) {
	// AVIF and HEIC are both ISOBMFF/"ftyp"-boxed containers, and goheif (see heic_cgo.go)
	// registers itself with image.Decode using a blanket "????ftyp" magic that matches any of
	// them — it has no way to tell an AVIF (AV1) file from an HEIC (HEVC) one by magic bytes
	// alone, so it wins the match and fails to decode. Dispatch AVIF explicitly by major brand
	// before falling through to the stdlib registry.
	if isAVIF(data) {
		img, err := avif.Decode(bytesReader(data))
		if err != nil {
			return nil, errors.New("unsupported image format (accept .bin, PNG, JPEG, HEIC, or AVIF)")
		}
		return applyExifOrientation(img, readExifOrientation(data)), nil
	}
	img, _, err := image.Decode(bytesReader(data))
	if err != nil {
		return nil, errors.New("unsupported image format (accept .bin, PNG, JPEG, HEIC, or AVIF)")
	}
	return applyExifOrientation(img, readExifOrientation(data)), nil
}

// isAVIF reports whether data starts with an ISOBMFF "ftyp" box whose major brand is avif/avis
// (a still image or an avif sequence) — see decodeAnyImage.
func isAVIF(data []byte) bool {
	if len(data) < 12 || string(data[4:8]) != "ftyp" {
		return false
	}
	brand := string(data[8:12])
	return brand == "avif" || brand == "avis"
}

func imageDisplaySize(raw []byte, name string) (int, int, error) {
	if strings.ToLower(filepath.Ext(name)) == ".bin" {
		return frameW, frameH, nil
	}
	img, err := decodeAnyImage(raw)
	if err != nil {
		return 0, 0, err
	}
	b := img.Bounds()
	return b.Dx(), b.Dy(), nil
}

func (s *ImageStore) fillDimensions(meta *ImageMeta) {
	if meta.Width > 0 && meta.Height > 0 {
		return
	}
	raw, err := os.ReadFile(s.rawPath(meta.ID))
	if err != nil {
		return
	}
	w, h, err := imageDisplaySize(raw, meta.Name)
	if err != nil || w <= 0 || h <= 0 {
		return
	}
	meta.Width, meta.Height = w, h
	_ = s.persistMeta(*meta)
	if s.cat != nil {
		_ = s.cat.UpdateDimensions(meta.ID, w, h)
	}
}

func resizeToFrame(img image.Image) image.Image { return resizeTo(img, frameW, frameH) }

func snapToPalette(img image.Image) (hi, lo [][]byte) {
	return snapToPaletteWithWipe(img, calibrationWipeGrid())
}

func snapToPaletteWithWipe(img image.Image, wipe [][]byte) (hi, lo [][]byte) {
	b := img.Bounds()
	h, w := b.Dy(), b.Dx()
	wipe = fitWipeGrid(wipe, w, h)
	hi = make([][]byte, h)
	lo = make([][]byte, h)
	for y := range h {
		hi[y] = make([]byte, w)
		for x := range w {
			r, g, bv, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			idx := nearestColor([3]float64{float64(r >> 8), float64(g >> 8), float64(bv >> 8)}, PaletteInkJoySend[:])
			hi[y][x] = hiBytes[idx]
		}
		lo[y] = wipe[y]
	}
	return
}

func indicesToHi(indices [][]byte) [][]byte {
	hi := make([][]byte, len(indices))
	for y, row := range indices {
		hi[y] = make([]byte, len(row))
		for x, idx := range row {
			hi[y][x] = hiBytes[idx]
		}
	}
	return hi
}

func newID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

type byteReader struct {
	data []byte
	pos  int
}

func (b *byteReader) Read(p []byte) (int, error) {
	if b.pos >= len(b.data) {
		return 0, io.EOF
	}
	n := copy(p, b.data[b.pos:])
	b.pos += n
	return n, nil
}

func bytesReader(data []byte) io.Reader { return &byteReader{data: data} }
