package audio

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/ziomciopoziomcio/digital-music-stand/client/localdb"
)

func TestRecorderAudio_PCMWriteReadAndSeekFidelity(t *testing.T) {
	dir := t.TempDir()
	pcmPath := filepath.Join(dir, "take1.pcm")

	f, err := os.Create(pcmPath)
	if err != nil {
		t.Fatalf("create pcm file: %v", err)
	}

	rec := &RecorderAudio{
		sampleRate:    44100,
		isRecording:   true,
		recordingPath: pcmPath,
		file:          f,
	}

	// Synthesize 1 second (44,100 samples) of 16-bit signed PCM little-endian
	const totalSamples = 44100
	expectedSamples := make([]int16, totalSamples)
	rawBytes := make([]byte, totalSamples*2)
	for i := 0; i < totalSamples; i++ {
		val := int16(16000.0 * math.Sin(2*math.Pi*440.0*float64(i)/44100.0))
		expectedSamples[i] = val
		binary.LittleEndian.PutUint16(rawBytes[i*2:i*2+2], uint16(val))
	}

	// Write in 1024-byte chunks via writeCapturedFrames
	for off := 0; off < len(rawBytes); off += 1024 {
		end := off + 1024
		if end > len(rawBytes) {
			end = len(rawBytes)
		}
		rec.writeCapturedFrames(rawBytes[off:end])
	}
	rec.isRecording = false
	_ = f.Close()
	rec.file = nil

	// Verify file contents match byte-for-byte
	diskBytes, err := os.ReadFile(pcmPath)
	if err != nil {
		t.Fatalf("read pcm file: %v", err)
	}
	if !bytes.Equal(diskBytes, rawBytes) {
		t.Fatalf("captured PCM file differs from input bytes (got %d bytes, want %d bytes)", len(diskBytes), len(rawBytes))
	}

	// Test playback reading, pause, and seek
	rec.playbackData = diskBytes
	rec.playbackFile = pcmPath
	rec.playbackOffset = 0
	rec.isPlaying = true
	rec.isPaused = false

	playing, paused, curSec, totSec, gotPath := rec.GetPlaybackState()
	if !playing || paused || curSec != 0 || math.Abs(totSec-1.0) > 0.001 || gotPath != pcmPath {
		t.Fatalf("unexpected initial playback state: playing=%v paused=%v cur=%.3f tot=%.3f path=%q",
			playing, paused, curSec, totSec, gotPath)
	}

	// Pause zeroes output without advancing offset
	if !rec.TogglePause() {
		t.Fatalf("expected TogglePause to return true")
	}
	outBuf := make([]byte, 2048)
	rec.readPlaybackFrames(outBuf)
	for i, b := range outBuf {
		if b != 0 {
			t.Fatalf("expected zeroed buffer while paused at byte %d, got %d", i, b)
		}
	}
	if rec.playbackOffset != 0 {
		t.Fatalf("expected playbackOffset to remain 0 while paused, got %d", rec.playbackOffset)
	}

	// Unpause and read entire stream in 2048-byte chunks
	if rec.TogglePause() {
		t.Fatalf("expected second TogglePause to unpause")
	}
	var reconstructed []byte
	for rec.playbackOffset < len(diskBytes) {
		chunk := make([]byte, 2048)
		before := rec.playbackOffset
		rec.readPlaybackFrames(chunk)
		readLen := rec.playbackOffset - before
		reconstructed = append(reconstructed, chunk[:readLen]...)
	}
	if !bytes.Equal(reconstructed, diskBytes) {
		t.Fatalf("playback stream did not match recorded PCM byte-for-byte")
	}

	// SeekAbsolute and SeekRelative clamping
	rec.SeekAbsolute(0.5)
	_, _, curSec, _, _ = rec.GetPlaybackState()
	if math.Abs(curSec-0.5) > 0.001 {
		t.Errorf("SeekAbsolute(0.5): got %.4fs", curSec)
	}
	rec.SeekRelative(-1.0)
	_, _, curSec, _, _ = rec.GetPlaybackState()
	if curSec != 0 {
		t.Errorf("SeekRelative(-1.0) should clamp to 0, got %.4fs", curSec)
	}
	rec.SeekRelative(5.0)
	if rec.playbackOffset != len(diskBytes)-2 {
		t.Errorf("SeekRelative(5.0) should clamp to len-2=%d, got %d", len(diskBytes)-2, rec.playbackOffset)
	}
}

func TestRecorderMetadata_SQLitePersistence(t *testing.T) {
	workDir := t.TempDir()
	t.Chdir(workDir)

	db, err := localdb.NewDBManager(filepath.Join(workDir, "rec_meta.db"))
	if err != nil {
		t.Fatalf("NewDBManager: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	srcPDF := filepath.Join(workDir, "s.pdf")
	_ = os.WriteFile(srcPDF, []byte("%PDF-1.4\n%%EOF\n"), 0644)
	scoreID, err := db.AddScore("Sonata", srcPDF)
	if err != nil {
		t.Fatalf("AddScore: %v", err)
	}

	pcmPath := filepath.Join(workDir, "take1.pcm")
	if err := db.AddRecording(scoreID, "Rehearsal Take 1", "Studio A", pcmPath); err != nil {
		t.Fatalf("AddRecording: %v", err)
	}

	recs, err := db.GetRecordingsForScore(scoreID)
	if err != nil || len(recs) != 1 {
		t.Fatalf("GetRecordingsForScore: got %+v err=%v", recs, err)
	}
	if recs[0].Name != "Rehearsal Take 1" || recs[0].Location != "Studio A" || recs[0].FilePath != pcmPath {
		t.Errorf("unexpected recording metadata: %+v", recs[0])
	}

	if err := db.UpdateRecording(recs[0].ID, "Final Take", "Stage"); err != nil {
		t.Fatalf("UpdateRecording: %v", err)
	}
	recs, _ = db.GetRecordingsForScore(scoreID)
	if recs[0].Name != "Final Take" || recs[0].Location != "Stage" {
		t.Errorf("UpdateRecording failed: %+v", recs[0])
	}

	if err := db.DeleteRecording(recs[0].ID); err != nil {
		t.Fatalf("DeleteRecording: %v", err)
	}
	recs, _ = db.GetRecordingsForScore(scoreID)
	if len(recs) != 0 {
		t.Errorf("expected 0 recordings after delete, got %d", len(recs))
	}
}
