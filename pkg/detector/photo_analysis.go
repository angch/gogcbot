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
	Analyzed             bool     `json:"analyzed"`
	Format               string   `json:"format,omitempty"`
	Width                int      `json:"width"`
	Height               int      `json:"height"`
	ByteSize             int      `json:"byte_size"`
	DHash                string   `json:"dhash,omitempty"`
	EdgeDensity          float64  `json:"edge_density"`
	UniformRatio         float64  `json:"uniform_ratio"`
	Top3ColorRatio       float64  `json:"top3_color_ratio,omitempty"`
	GrayscaleRatio       float64  `json:"grayscale_ratio,omitempty"`
	AxisAlignedEdgeRatio float64  `json:"axis_aligned_edge_ratio,omitempty"`
	CornerEdgeDensity    float64  `json:"corner_edge_density,omitempty"`
	CenterEdgeDensity    float64  `json:"center_edge_density,omitempty"`
	Blockiness           float64  `json:"blockiness,omitempty"`
	BimodalRatio         float64  `json:"bimodal_ratio,omitempty"`
	SkinToneRatio        float64  `json:"skin_tone_ratio,omitempty"`
	TextBandRatio        float64  `json:"text_band_ratio,omitempty"`
	HasTextBands         bool     `json:"has_text_bands,omitempty"`
	HasQRPattern         bool     `json:"has_qr_pattern,omitempty"`
	IsGraphicOrBanner    bool     `json:"is_graphic_or_banner"`
	RiskScore            int      `json:"risk_score"`
	Signals              []string `json:"signals,omitempty"`
	MatchedBadHash       bool     `json:"matched_bad_hash,omitempty"`
	MatchDistance        int      `json:"match_distance,omitempty"`
	MatchLabel           string   `json:"match_label,omitempty"`
}

// AnalyzeProfilePhoto decodes an image byte slice and computes visual risk signals
// (e.g. promotional graphic/banner/text-heavy screenshot heuristics vs natural photos).
func AnalyzeProfilePhoto(data []byte) *PhotoAnalysis {
	res := &PhotoAnalysis{
		ByteSize: len(data),
	}
	const maxPhotoBytes = 5 * 1024 * 1024
	if len(data) == 0 || len(data) > maxPhotoBytes {
		return res
	}

	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return res
	}
	const maxImagePixels = 4_000_000
	if int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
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
	const gridN = 64
	nx := min(w, gridN)
	ny := min(h, gridN)

	lums := make([]float64, nx*ny)
	var colorBuckets [4096]int
	totalSamples := nx * ny
	grayscalePixels := 0
	bimodalPixels := 0
	skinPixels := 0

	for y := 0; y < ny; y++ {
		sy := bounds.Min.Y + (y*h)/ny
		rowOff := y * nx
		for x := 0; x < nx; x++ {
			sx := bounds.Min.X + (x*w)/nx
			r8, g8, b8 := safeRGB8(img, sx, sy)

			lum := 0.299*float64(r8) + 0.587*float64(g8) + 0.114*float64(b8)
			lums[rowOff+x] = lum
			if lum < 30.0 || lum > 225.0 {
				bimodalPixels++
			}
			mx := max(r8, max(g8, b8))
			mn := min(r8, min(g8, b8))
			if mx-mn < 12 {
				grayscalePixels++
			}
			if r8 > 95 && g8 > 40 && b8 > 20 && int(mx)-int(mn) > 15 && int(r8)-int(g8) > 15 && r8 > g8 && r8 > b8 {
				skinPixels++
			}

			// Quantize RGB to 4 bits per channel (4096 buckets) to measure flat/uniform backgrounds.
			bucket := (uint16(r8>>4) << 8) | (uint16(g8>>4) << 4) | uint16(b8>>4)
			colorBuckets[bucket]++
		}
	}

	var top1, top2, top3 int
	for _, cnt := range colorBuckets {
		if cnt > top1 {
			top3, top2, top1 = top2, top1, cnt
		} else if cnt > top2 {
			top3, top2 = top2, cnt
		} else if cnt > top3 {
			top3 = cnt
		}
	}
	res.UniformRatio = float64(top1) / float64(totalSamples)
	res.Top3ColorRatio = float64(top1+top2+top3) / float64(totalSamples)
	res.GrayscaleRatio = float64(grayscalePixels) / float64(totalSamples)
	res.BimodalRatio = float64(bimodalPixels) / float64(totalSamples)
	res.SkinToneRatio = float64(skinPixels) / float64(totalSamples)

	// Measure high-contrast edges, center vs corner density, and axis-aligned orientation.
	edgePairs := 0
	sharpEdges := 0
	centerPairs, centerEdges := 0, 0
	cornerPairs, cornerEdges := 0, 0
	strongGrads, axisAligned := 0, 0
	const edgeThreshold = 40.0
	for y := 0; y < ny; y++ {
		rowOff := y * nx
		inCenterY := y >= ny/4 && y < (3*ny)/4
		inCornerY := !inCenterY
		for x := 0; x < nx; x++ {
			cur := lums[rowOff+x]
			inCenter := inCenterY && x >= nx/4 && x < (3*nx)/4
			inCorner := inCornerY && (x < nx/4 || x >= (3*nx)/4)
			if x+1 < nx {
				edgePairs++
				isEdge := math.Abs(cur-lums[rowOff+x+1]) >= edgeThreshold
				if isEdge {
					sharpEdges++
				}
				if inCenter {
					centerPairs++
					if isEdge {
						centerEdges++
					}
				} else if inCorner {
					cornerPairs++
					if isEdge {
						cornerEdges++
					}
				}
			}
			if y+1 < ny {
				edgePairs++
				isEdge := math.Abs(cur-lums[rowOff+nx+x]) >= edgeThreshold
				if isEdge {
					sharpEdges++
				}
				if inCenter {
					centerPairs++
					if isEdge {
						centerEdges++
					}
				} else if inCorner {
					cornerPairs++
					if isEdge {
						cornerEdges++
					}
				}
			}
			if x+1 < nx && y+1 < ny {
				gx := math.Abs(lums[rowOff+x+1] - cur)
				gy := math.Abs(lums[rowOff+nx+x] - cur)
				if gx+gy >= edgeThreshold {
					strongGrads++
					if gx >= 2.0*gy || gy >= 2.0*gx {
						axisAligned++
					}
				}
			}
		}
	}
	if edgePairs > 0 {
		res.EdgeDensity = float64(sharpEdges) / float64(edgePairs)
	}
	if centerPairs > 0 {
		res.CenterEdgeDensity = float64(centerEdges) / float64(centerPairs)
	}
	if cornerPairs > 0 {
		res.CornerEdgeDensity = float64(cornerEdges) / float64(cornerPairs)
	}
	if strongGrads > 0 {
		res.AxisAlignedEdgeRatio = float64(axisAligned) / float64(strongGrads)
	}
	res.Blockiness = computeBlockiness(img)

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

	res.TextBandRatio, res.HasTextBands = detectTextBands(lums, nx, ny)
	if res.HasTextBands {
		res.Signals = append(res.Signals, "text_band_layout")
	}

	res.HasQRPattern = detectQRFinderPattern(lums, nx, ny)
	if res.HasQRPattern {
		res.Signals = append(res.Signals, "qr_finder_pattern")
	}
	if res.Top3ColorRatio >= 0.70 {
		res.Signals = append(res.Signals, "flat_palette")
	}
	if res.GrayscaleRatio >= 0.85 {
		res.Signals = append(res.Signals, "grayscale_dominant")
	}
	if res.AxisAlignedEdgeRatio >= 0.75 {
		res.Signals = append(res.Signals, "axis_aligned_edges")
	}

	res.DHash = computeDHash(img)

	return res
}

// computeBlockiness measures the ratio of luminance discontinuity at 8x8 JPEG block
// boundaries vs interior pixels across up to 16 sampled rows (<20us).
func computeBlockiness(img image.Image) float64 {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 16 || h < 8 {
		return 0
	}
	rowStep := max(1, h/16)
	var bndSum, intSum float64
	var bndCnt, intCnt int
	lumAt := func(x, y int) float64 {
		r8, g8, b8 := safeRGB8(img, x, y)
		return 0.299*float64(r8) + 0.587*float64(g8) + 0.114*float64(b8)
	}
	for y := b.Min.Y; y < b.Max.Y; y += rowStep {
		for x := b.Min.X + 8; x < b.Max.X; x += 8 {
			bndSum += math.Abs(lumAt(x, y) - lumAt(x-1, y))
			bndCnt++
			if x+4 < b.Max.X {
				intSum += math.Abs(lumAt(x+4, y) - lumAt(x+3, y))
				intCnt++
			}
		}
	}
	if bndCnt == 0 || intCnt == 0 {
		return 0
	}
	avgInt := intSum / float64(intCnt)
	if avgInt < 1.0 {
		avgInt = 1.0
	}
	return (bndSum / float64(bndCnt)) / avgInt
}

// detectTextBands measures horizontal bands of high-frequency vertical strokes
// separated by quieter gaps, characteristic of promotional text banners.
func detectTextBands(lums []float64, nx, ny int) (float64, bool) {
	if nx < 8 || ny < 8 || len(lums) < nx*ny {
		return 0, false
	}
	const strokeThreshold = 35.0
	activeRows := 0
	bandSwitches := 0
	prevActive := false
	for y := 0; y < ny; y++ {
		rowOff := y * nx
		transitions := 0
		for x := 0; x+1 < nx; x++ {
			if math.Abs(lums[rowOff+x]-lums[rowOff+x+1]) >= strokeThreshold {
				transitions++
			}
		}
		active := transitions >= 5
		if active {
			activeRows++
		}
		if y > 0 && active != prevActive {
			bandSwitches++
		}
		prevActive = active
	}
	ratio := float64(activeRows) / float64(ny)
	hasBands := activeRows >= 4 && bandSwitches >= 4 && ratio >= 0.12 && ratio <= 0.85
	return ratio, hasBands
}

// detectQRFinderPattern scans a binarized luminance grid for 2D 1:1:3:1:1 QR finder patterns.
func detectQRFinderPattern(lums []float64, nx, ny int) bool {
	if nx < 14 || ny < 14 || len(lums) < nx*ny {
		return false
	}
	var sum float64
	for _, v := range lums {
		sum += v
	}
	thresh := sum / float64(len(lums))

	isDark := func(x, y int) bool {
		return lums[y*nx+x] < thresh
	}
	matchesRatio := func(c [5]int) bool {
		total := c[0] + c[1] + c[2] + c[3] + c[4]
		if total < 7 {
			return false
		}
		unit := float64(total) / 7.0
		maxVar := unit * 0.40
		if maxVar < 0.6 {
			maxVar = 0.6
		}
		return math.Abs(float64(c[0])-unit) <= maxVar &&
			math.Abs(float64(c[1])-unit) <= maxVar &&
			math.Abs(float64(c[2])-3*unit) <= 2.5*maxVar &&
			math.Abs(float64(c[3])-unit) <= maxVar &&
			math.Abs(float64(c[4])-unit) <= maxVar
	}

	checkVertical := func(cx, cy int) bool {
		var c [5]int
		y := cy
		for y >= 0 && isDark(cx, y) {
			c[2]++
			y--
		}
		if y < 0 {
			return false
		}
		for y >= 0 && !isDark(cx, y) {
			c[1]++
			y--
		}
		if y < 0 {
			return false
		}
		for y >= 0 && isDark(cx, y) {
			c[0]++
			y--
		}
		y = cy + 1
		for y < ny && isDark(cx, y) {
			c[2]++
			y++
		}
		if y >= ny {
			return false
		}
		for y < ny && !isDark(cx, y) {
			c[3]++
			y++
		}
		if y >= ny {
			return false
		}
		for y < ny && isDark(cx, y) {
			c[4]++
			y++
		}
		return c[0] > 0 && c[1] > 0 && c[2] > 0 && c[3] > 0 && c[4] > 0 && matchesRatio(c)
	}

	type finderPt struct{ x, y int }
	var centers []finderPt
	recordFinder := func(cx, cy int) bool {
		for _, pt := range centers {
			if (cx-pt.x)*(cx-pt.x)+(cy-pt.y)*(cy-pt.y) <= 25 {
				return false
			}
		}
		centers = append(centers, finderPt{x: cx, y: cy})
		return len(centers) >= 2
	}

	for y := 2; y < ny-2; y++ {
		var c [5]int
		state := 0
		for x := 0; x < nx; x++ {
			dark := isDark(x, y)
			if dark {
				switch state {
				case 0, 2, 4:
					c[state]++
				case 1, 3:
					state++
					c[state]++
				}
			} else {
				switch state {
				case 1, 3:
					c[state]++
				case 0, 2:
					state++
					c[state]++
				case 4:
					if matchesRatio(c) {
						cx := x - c[4] - c[3] - c[2]/2
						if cx >= 0 && cx < nx && checkVertical(cx, y) && recordFinder(cx, y) {
							return true
						}
					}
					c[0] = c[2]
					c[1] = c[3]
					c[2] = c[4]
					c[3] = 1
					c[4] = 0
					state = 3
				}
			}
		}
		if state == 4 && matchesRatio(c) {
			cx := nx - c[4] - c[3] - c[2]/2
			if cx >= 0 && cx < nx && checkVertical(cx, y) && recordFinder(cx, y) {
				return true
			}
		}
	}
	return false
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
		y0 := b.Min.Y + (y*h)/8
		y1 := b.Min.Y + ((y+1)*h)/8
		if y1 <= y0 {
			y1 = y0 + 1
		}
		stepY := max(1, (y1-y0)/4)
		for x := 0; x < 9; x++ {
			x0 := b.Min.X + (x*w)/9
			x1 := b.Min.X + ((x+1)*w)/9
			if x1 <= x0 {
				x1 = x0 + 1
			}
			stepX := max(1, (x1-x0)/4)
			var sum float64
			var cnt int
			for sy := y0; sy < y1; sy += stepY {
				for sx := x0; sx < x1; sx += stepX {
					r8, g8, b8 := safeRGB8(img, sx, sy)
					sum += 0.299*float64(r8) + 0.587*float64(g8) + 0.114*float64(b8)
					cnt++
				}
			}
			if cnt > 0 {
				grid[y][x] = sum / float64(cnt)
			}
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

func safeRGB8(img image.Image, x, y int) (uint8, uint8, uint8) {
	c := img.At(x, y)
	if c == nil {
		return 0, 0, 0
	}
	r, g, b, _ := c.RGBA()
	return uint8(r >> 8), uint8(g >> 8), uint8(b >> 8)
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
