package pdf_test

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"math/rand"
	"os"
	"strings"
	"testing"
)

type pdfBuilder struct {
	buf     bytes.Buffer
	offsets []int
}

func newPDFBuilder() *pdfBuilder {
	b := &pdfBuilder{}
	b.buf.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	return b
}

func (b *pdfBuilder) addObject(body []byte) int {
	objNum := len(b.offsets) + 1
	b.offsets = append(b.offsets, b.buf.Len())
	fmt.Fprintf(&b.buf, "%d 0 obj\n", objNum)
	b.buf.Write(body)
	if len(body) == 0 || body[len(body)-1] != '\n' {
		b.buf.WriteByte('\n')
	}
	b.buf.WriteString("endobj\n")
	return objNum
}

func (b *pdfBuilder) writeToFile(t testing.TB, path string, catalogObj int) {
	t.Helper()
	xrefOffset := b.buf.Len()
	fmt.Fprintf(&b.buf, "xref\n0 %d\n", len(b.offsets)+1)
	b.buf.WriteString("0000000000 65535 f \n")
	for _, off := range b.offsets {
		fmt.Fprintf(&b.buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b.buf, "trailer\n<< /Size %d /Root %d 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(b.offsets)+1, catalogObj, xrefOffset)
	if err := os.WriteFile(path, b.buf.Bytes(), 0644); err != nil {
		t.Fatalf("write PDF fixture %s: %v", path, err)
	}
}

// generateVectorSheetMusicPDF generates a multi-page A4 vector PDF mimicking sheet music
// (5-line staves, barlines, noteheads, stems, beams, and measure/page labels).
func generateVectorSheetMusicPDF(t testing.TB, path string, numPages int) {
	t.Helper()
	b := newPDFBuilder()

	// Object 1: Helvetica font
	fontObj := b.addObject([]byte("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"))

	// Reserve object IDs: pagesRoot = 2, then for each page: pageObj + contentObj
	pagesObjNum := 2
	b.offsets = append(b.offsets, 0) // placeholder for object 2

	var kidsRefs []string
	for p := 0; p < numPages; p++ {
		var cs bytes.Buffer
		fmt.Fprintf(&cs, "BT /F1 14 Tf 250 805 Td (Score Page %d) Tj ET\n", p+1)
		cs.WriteString("0.6 w 0 0 0 RG 0 0 0 rg\n")

		// Draw 6 grand staves per page with barlines, noteheads, stems, and beams
		for staff := 0; staff < 6; staff++ {
			baseY := 720 - staff*115
			for line := 0; line < 5; line++ {
				y := baseY - line*8
				fmt.Fprintf(&cs, "50 %d m 545 %d l S\n", y, y)
			}
			// Barlines and notes
			for bar := 0; bar < 5; bar++ {
				bx := 50 + bar*123
				fmt.Fprintf(&cs, "%d %d m %d %d l S\n", bx, baseY, bx, baseY-32)
				if bar < 4 {
					for beat := 0; beat < 4; beat++ {
						nx := bx + 20 + beat*24
						ny := baseY - ((p+staff+bar+beat)%5)*8
						// Notehead (filled rectangle approximation) + stem
						fmt.Fprintf(&cs, "%d %d 6 5 re f\n", nx, ny-2)
						fmt.Fprintf(&cs, "%d %d m %d %d l S\n", nx+6, ny, nx+6, ny+22)
					}
					// Beam across the 4 notes
					fmt.Fprintf(&cs, "%d %d 78 3 re f\n", bx+26, baseY+20)
				}
			}
		}

		contentBytes := cs.Bytes()
		contentBody := fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(contentBytes), contentBytes)
		contentObj := b.addObject([]byte(contentBody))

		pageObj := len(b.offsets) + 1
		pageBody := fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 %d 0 R >> >> /Contents %d 0 R >>",
			pagesObjNum, fontObj, contentObj)
		b.addObject([]byte(pageBody))
		kidsRefs = append(kidsRefs, fmt.Sprintf("%d 0 R", pageObj))
	}

	// Patch object 2 (/Pages) at its real offset at the end, then catalog
	b.offsets[pagesObjNum-1] = b.buf.Len()
	fmt.Fprintf(&b.buf, "%d 0 obj\n<< /Type /Pages /Kids [%s] /Count %d >>\nendobj\n",
		pagesObjNum, strings.Join(kidsRefs, " "), numPages)

	catalogObj := b.addObject([]byte(fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R >>", pagesObjNum)))
	b.writeToFile(t, path, catalogObj)
}

// generateRasterSheetMusicPDF generates a multi-page A4 PDF where each page embeds a
// 1240x1754 (~150 DPI A4) FlateDecode grayscale scan-like raster image with seeded noise.
func generateRasterSheetMusicPDF(t testing.TB, path string, numPages int) {
	t.Helper()
	const imgW, imgH = 1240, 1754

	b := newPDFBuilder()
	pagesObjNum := 1
	b.offsets = append(b.offsets, 0) // placeholder for /Pages object 1

	rng := rand.New(rand.NewSource(42))
	rawPixels := make([]byte, imgW*imgH)

	var kidsRefs []string
	for p := 0; p < numPages; p++ {
		// Fill white paper with light scan grain
		for i := range rawPixels {
			rawPixels[i] = byte(245 + rng.Intn(11))
		}
		// Draw horizontal staff lines & dark note blobs so zlib compression is realistic
		for staff := 0; staff < 8; staff++ {
			baseY := 140 + staff*190
			for line := 0; line < 5; line++ {
				y := baseY + line*14
				rowOff := y * imgW
				for x := 90; x < imgW-90; x++ {
					rawPixels[rowOff+x] = 25
				}
			}
			for note := 0; note < 14; note++ {
				nx := 120 + note*72 + ((p * 7) % 19)
				ny := baseY + ((p+staff+note)%5)*14
				for dy := -6; dy <= 6; dy++ {
					for dx := -8; dx <= 8; dx++ {
						if dx*dx+dy*dy <= 52 {
							yy := ny + dy
							xx := nx + dx
							if yy >= 0 && yy < imgH && xx >= 0 && xx < imgW {
								rawPixels[yy*imgW+xx] = 15
							}
						}
					}
				}
				// Stem
				for sy := 0; sy < 42 && ny-sy >= 0; sy++ {
					rawPixels[(ny-sy)*imgW+nx+7] = 15
				}
			}
		}

		var compBuf bytes.Buffer
		zw := zlib.NewWriter(&compBuf)
		_, _ = zw.Write(rawPixels)
		_ = zw.Close()
		compData := compBuf.Bytes()

		var imgObjBuf bytes.Buffer
		fmt.Fprintf(&imgObjBuf, "<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>\nstream\n",
			imgW, imgH, len(compData))
		imgObjBuf.Write(compData)
		imgObjBuf.WriteString("\nendstream")
		imgObj := b.addObject(imgObjBuf.Bytes())

		streamCmd := "q 595 0 0 842 0 0 cm /Im0 Do Q"
		contentBody := fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(streamCmd), streamCmd)
		contentObj := b.addObject([]byte(contentBody))

		pageObj := len(b.offsets) + 1
		pageBody := fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 595 842] /Resources << /XObject << /Im0 %d 0 R >> >> /Contents %d 0 R >>",
			pagesObjNum, imgObj, contentObj)
		b.addObject([]byte(pageBody))
		kidsRefs = append(kidsRefs, fmt.Sprintf("%d 0 R", pageObj))
	}

	b.offsets[pagesObjNum-1] = b.buf.Len()
	fmt.Fprintf(&b.buf, "%d 0 obj\n<< /Type /Pages /Kids [%s] /Count %d >>\nendobj\n",
		pagesObjNum, strings.Join(kidsRefs, " "), numPages)

	catalogObj := b.addObject([]byte(fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R >>", pagesObjNum)))
	b.writeToFile(t, path, catalogObj)
}
