package detector

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"math/bits"
	"strconv"
)

// PhotoAnalysis holds visual heuristics extracted from a user's downloaded profile photo.
type PhotoAnalysis struct {
	Analyzed          bool     `json:"analyzed"`
	Format            string   `json:"format,omitempty"`
	Width             int      `json:"width"`
	Height            int      `json:"height"`
	ByteSize          int      `json:"byte_size"`
	DHash             string   `json:"dhash,omitempty"`
	EdgeDensity       float64  `json:"edge_density"`
	UniformRatio      float64  `json:"uniform_ratio"`
	IsGraphicOrBanner bool     `json:"is_graphic_or_banner"`
	RiskScore         int      `json:"risk_score"`
	Signals           []string `json:"signals,omitempty"`
	MatchedBadHash    bool     `json:"matched_bad_hash,omitempty"`
	MatchDistance     int      `json:"match_distance,omitempty"`
	MatchLabel        string   `json:"match_label,omitempty"`
}

// AnalyzeProfilePhoto decodes an image byte slice and computes visual risk signals
// (e.g. promotional graphic/banner/text-heavy screenshot heuristics vs natural photos).
func AnalyzeProfilePhoto(data []byte) *PhotoAnalysis {
	res := &PhotoAnalysis{
		ByteSize: len(data),
	}
	if len(data) == 0 {
		return res
	}

	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return res
	}

	bounds := img.Bounds()
	w := bounds.Dx()
	h := bounds.Dy()
	if w <= 0 || h <= 0 {
		return res
	}

	res.Analyzed = true
	res.Format = format
	res.Width = w
	res.Height = h

	// Sample up to a 64x64 grid for fast, deterministic pixel analysis.
	stepX := max(1, w/64)
	stepY := max(1, h/64)

	var lums [][]float64
	colorBuckets := make(map[uint16]int)
	totalSamples := 0

	for y := bounds.Min.Y; y < bounds.Max.Y; y += stepY {
		var row []float64
		for x := bounds.Min.X; x < bounds.Max.X; x += stepX {
			r, g, b, _ := img.At(x, y).RGBA()
			r8 := uint8(r >> 8)
			g8 := uint8(g >> 8)
			b8 := uint8(b >> 8)

			lum := 0.299*float64(r8) + 0.587*float64(g8) + 0.114*float64(b8)
			row = append(row, lum)

			// Quantize RGB to 4 bits per channel (4096 buckets) to measure flat/uniform backgrounds.
			bucket := (uint16(r8>>4) << 8) | (uint16(g8>>4) << 4) | uint16(b8>>4)
			colorBuckets[bucket]++
			totalSamples++
		}
		lums = append(lums, row)
	}

	if totalSamples == 0 {
		return res
	}

	maxBucketCount := 0
	for _, cnt := range colorBuckets {
		if cnt > maxBucketCount {
			maxBucketCount = cnt
		}
	}
	res.UniformRatio = float64(maxBucketCount) / float64(totalSamples)

	// Measure high-contrast edges between adjacent sampled pixels.
	edgePairs := 0
	sharpEdges := 0
	const edgeThreshold = 40.0
	for y := 0; y < len(lums); y++ {
		for x := 0; x < len(lums[y]); x++ {
			if x+1 < len(lums[y]) {
				edgePairs++
				if math.Abs(lums[y][x]-lums[y][x+1]) >= edgeThreshold {
					sharpEdges++
				}
			}
			if y+1 < len(lums) && x < len(lums[y+1]) {
				edgePairs++
				if math.Abs(lums[y][x]-lums[y+1][x]) >= edgeThreshold {
					sharpEdges++
				}
			}
		}
	}
	if edgePairs > 0 {
		res.EdgeDensity = float64(sharpEdges) / float64(edgePairs)
	}

	res.RiskScore = 5
	res.Signals = append(res.Signals, "photo_verified")

	// Flat/solid background combined with sharp edges, or very dense high-contrast graphics/QR/text.
	if (res.UniformRatio >= 0.45 && res.EdgeDensity >= 0.12) || res.EdgeDensity >= 0.30 {
		res.IsGraphicOrBanner = true
		res.RiskScore += 15
		res.Signals = append(res.Signals, "graphic_or_text_banner")
	}

	if w < 160 || h < 160 {
		res.RiskScore += 5
		res.Signals = append(res.Signals, "low_res_avatar")
	}

	res.DHash = computeDHash(img)

	return res
}

// computeDHash computes a non-reversible 64-bit difference hash (9x8 luminance grid)
// formatted as 16 lowercase hex characters.
func computeDHash(img image.Image) string {
	b := img.Bounds()
	w := b.Dx()
	h := b.Dy()
	if w <= 0 || h <= 0 {
		return ""
	}
	var grid [8][9]float64
	for y := 0; y < 8; y++ {
		sy := b.Min.Y + (y*h)/8
		for x := 0; x < 9; x++ {
			sx := b.Min.X + (x*w)/9
			r, g, bl, _ := img.At(sx, sy).RGBA()
			grid[y][x] = 0.299*float64(r>>8) + 0.587*float64(g>>8) + 0.114*float64(bl>>8)
		}
	}
	var hash uint64
	bit := 0
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			if grid[y][x] > grid[y][x+1] {
				hash |= 1 << uint(bit)
			}
			bit++
		}
	}
	return fmt.Sprintf("%016x", hash)
}

// HammingDistanceHex returns the bit Hamming distance between two 16-char hex dHashes,
// or -1 if either hash is invalid.
func HammingDistanceHex(a, b string) int {
	if len(a) != 16 || len(b) != 16 {
		return -1
	}
	ua, errA := strconv.ParseUint(a, 16, 64)
	ub, errB := strconv.ParseUint(b, 16, 64)
	if errA != nil || errB != nil {
		return -1
	}
	return bits.OnesCount64(ua ^ ub)
}
