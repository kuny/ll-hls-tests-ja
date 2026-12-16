package experiment

import (
	"bufio"
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"math/rand"
	"testing"
)

func makeJPEG(t testing.TB, seed int64) []byte {
	t.Helper()
	rng := rand.New(rand.NewSource(seed))
	img := image.NewRGBA(image.Rect(0, 0, 64, 48))
	for i := range img.Pix {
		img.Pix[i] = uint8(rng.Intn(256)) // ノイズ画像で FF を多く含むエントロピーデータを作る
	}
	img.Set(0, 0, color.White)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// withComment は SOI の直後に、FF D9 を含む COM セグメントを挿入する。
func withComment(j []byte) []byte {
	com := []byte{0xFF, 0xFE, 0x00, 0x06, 'a', 0xFF, 0xD9, 'b'}
	out := append([]byte{}, j[:2]...)
	out = append(out, com...)
	return append(out, j[2:]...)
}

func TestReadJPEGStream(t *testing.T) {
	imgs := [][]byte{makeJPEG(t, 1), withComment(makeJPEG(t, 2)), makeJPEG(t, 3)}
	var stream bytes.Buffer
	stream.WriteString("garbage\xff\x00")
	for _, img := range imgs {
		stream.Write(img)
	}

	r := bufio.NewReader(&stream)
	for i, want := range imgs {
		got, err := readJPEG(r)
		if err != nil {
			t.Fatalf("image %d: %v", i, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("image %d: got %d bytes, want %d bytes", i, len(got), len(want))
		}
		if _, err := jpeg.Decode(bytes.NewReader(got)); err != nil {
			t.Fatalf("image %d: decode: %v", i, err)
		}
	}
	if _, err := readJPEG(r); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF at end of stream, got %v", err)
	}
}

func TestReadJPEGTruncated(t *testing.T) {
	img := makeJPEG(t, 4)
	r := bufio.NewReader(bytes.NewReader(img[:len(img)/2]))
	if _, err := readJPEG(r); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected io.ErrUnexpectedEOF, got %v", err)
	}
}
