package network_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/ziomciopoziomcio/digital-music-stand/client/localdb"
	"github.com/ziomciopoziomcio/digital-music-stand/client/network"
	"github.com/ziomciopoziomcio/digital-music-stand/contracts/gen/concertpb"
	"github.com/ziomciopoziomcio/digital-music-stand/contracts/gen/scorepb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type fakeDownloadStream struct {
	grpc.ClientStream
	chunks [][]byte
	idx    int
}

func (f *fakeDownloadStream) Recv() (*scorepb.DownloadScoreResponse, error) {
	if f.idx >= len(f.chunks) {
		return nil, io.EOF
	}
	c := f.chunks[f.idx]
	f.idx++
	return &scorepb.DownloadScoreResponse{ChunkData: c}, nil
}

func (f *fakeDownloadStream) Header() (metadata.MD, error) { return nil, nil }
func (f *fakeDownloadStream) Trailer() metadata.MD         { return nil }
func (f *fakeDownloadStream) CloseSend() error             { return nil }
func (f *fakeDownloadStream) Context() context.Context     { return context.Background() }
func (f *fakeDownloadStream) SendMsg(m interface{}) error  { return nil }
func (f *fakeDownloadStream) RecvMsg(m interface{}) error  { return nil }

type remoteScoreRecord struct {
	meta *scorepb.Score
	data []byte
}

type fakeScoreServiceClient struct {
	scorepb.ScoreServiceClient
	mu           sync.Mutex
	scores       map[string]*remoteScoreRecord
	deletedCalls []string
	updatedCalls []string
	createdCalls []string
}

func newFakeScoreClient() *fakeScoreServiceClient {
	return &fakeScoreServiceClient{
		scores: make(map[string]*remoteScoreRecord),
	}
}

func (f *fakeScoreServiceClient) CreateScore(ctx context.Context, in *scorepb.CreateScoreRequest, opts ...grpc.CallOption) (*scorepb.CreateScoreResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := in.GetId()
	chk := "srv-chk-created-" + id
	f.scores[id] = &remoteScoreRecord{
		meta: &scorepb.Score{
			Id:            id,
			Name:          in.GetName(),
			Checksum:      chk,
			FileExtension: in.GetFileExtension(),
			IsOwner:       true,
		},
		data: append([]byte(nil), in.GetFileData()...),
	}
	f.createdCalls = append(f.createdCalls, id)
	return &scorepb.CreateScoreResponse{Id: id, Checksum: chk}, nil
}

func (f *fakeScoreServiceClient) UpdateScore(ctx context.Context, in *scorepb.UpdateScoreRequest, opts ...grpc.CallOption) (*scorepb.UpdateScoreResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := f.scores[in.GetId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "not found")
	}
	rec.meta.Name = in.GetName()
	rec.meta.Checksum = "srv-chk-updated-" + in.GetId()
	f.updatedCalls = append(f.updatedCalls, in.GetId())
	return &scorepb.UpdateScoreResponse{Checksum: rec.meta.Checksum}, nil
}

func (f *fakeScoreServiceClient) DeleteScore(ctx context.Context, in *scorepb.DeleteScoreRequest, opts ...grpc.CallOption) (*scorepb.DeleteScoreResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.scores, in.GetId())
	f.deletedCalls = append(f.deletedCalls, in.GetId())
	return &scorepb.DeleteScoreResponse{Message: "deleted"}, nil
}

func (f *fakeScoreServiceClient) ListMyScores(ctx context.Context, in *scorepb.ListMyScoresRequest, opts ...grpc.CallOption) (*scorepb.ListMyScoresResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var list []*scorepb.Score
	for _, rec := range f.scores {
		list = append(list, proto.Clone(rec.meta).(*scorepb.Score))
	}
	return &scorepb.ListMyScoresResponse{Scores: list}, nil
}

func (f *fakeScoreServiceClient) DownloadScore(ctx context.Context, in *scorepb.DownloadScoreRequest, opts ...grpc.CallOption) (grpc.ServerStreamingClient[scorepb.DownloadScoreResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := f.scores[in.GetScoreId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "not found")
	}
	return &fakeDownloadStream{chunks: [][]byte{rec.data}}, nil
}

type fakeConcertServiceClient struct {
	concertpb.ConcertServiceClient
	mu           sync.Mutex
	concerts     map[string]*concertpb.Concert
	deletedCalls []string
	createdCalls []string
	updatedCalls []string
}

func newFakeConcertClient() *fakeConcertServiceClient {
	return &fakeConcertServiceClient{
		concerts: make(map[string]*concertpb.Concert),
	}
}

func (f *fakeConcertServiceClient) CreateConcert(ctx context.Context, in *concertpb.CreateConcertRequest, opts ...grpc.CallOption) (*concertpb.CreateConcertResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := in.GetId()
	chk := "chk-concert-created"
	items := make([]*concertpb.ConcertItem, 0, len(in.GetItems()))
	for idx, it := range in.GetItems() {
		itemID := it.GetId()
		if itemID == "" {
			itemID = "srv-item-" + string(rune('a'+idx))
		}
		items = append(items, &concertpb.ConcertItem{
			Id:          itemID,
			Order:       it.GetOrder(),
			ScoreId:     it.ScoreId,
			BreakMin:    it.BreakMin,
			CustomTitle: it.CustomTitle,
		})
	}
	f.concerts[id] = &concertpb.Concert{
		Id:        id,
		Name:      in.GetName(),
		Location:  in.GetLocation(),
		StartTime: in.GetStartTime(),
		Checksum:  chk,
		Items:     items,
		IsOwner:   true,
		CanEdit:   true,
	}
	f.createdCalls = append(f.createdCalls, id)
	return &concertpb.CreateConcertResponse{Id: id, Checksum: chk}, nil
}

func (f *fakeConcertServiceClient) UpdateConcert(ctx context.Context, in *concertpb.UpdateConcertRequest, opts ...grpc.CallOption) (*concertpb.UpdateConcertResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.concerts[in.GetId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "not found")
	}
	c.Name = in.GetName()
	c.Location = in.GetLocation()
	c.StartTime = in.GetStartTime()
	if len(in.GetItems()) > 0 {
		items := make([]*concertpb.ConcertItem, 0, len(in.GetItems()))
		for idx, it := range in.GetItems() {
			itemID := it.GetId()
			if itemID == "" {
				itemID = "srv-upd-" + string(rune('a'+idx))
			}
			items = append(items, &concertpb.ConcertItem{
				Id:          itemID,
				Order:       it.GetOrder(),
				ScoreId:     it.ScoreId,
				BreakMin:    it.BreakMin,
				CustomTitle: it.CustomTitle,
			})
		}
		c.Items = items
	}
	c.Checksum = "chk-concert-updated-" + string(rune('0'+len(c.Items)))
	f.updatedCalls = append(f.updatedCalls, in.GetId())
	return &concertpb.UpdateConcertResponse{Checksum: c.Checksum}, nil
}

func (f *fakeConcertServiceClient) AddConcertItem(ctx context.Context, in *concertpb.AddConcertItemRequest, opts ...grpc.CallOption) (*concertpb.AddConcertItemResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.concerts[in.GetConcertId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "concert not found")
	}
	itemID := "srv-item-" + string(rune('a'+len(c.Items)))
	c.Items = append(c.Items, &concertpb.ConcertItem{
		Id:       itemID,
		Order:    in.GetOrder(),
		ScoreId:  in.ScoreId,
		BreakMin: in.BreakMin,
	})
	return &concertpb.AddConcertItemResponse{Id: itemID}, nil
}

func (f *fakeConcertServiceClient) DeleteConcert(ctx context.Context, in *concertpb.DeleteConcertRequest, opts ...grpc.CallOption) (*concertpb.DeleteConcertResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.concerts, in.GetId())
	f.deletedCalls = append(f.deletedCalls, in.GetId())
	return &concertpb.DeleteConcertResponse{Message: "deleted"}, nil
}

func (f *fakeConcertServiceClient) ListMyConcerts(ctx context.Context, in *concertpb.ListMyConcertsRequest, opts ...grpc.CallOption) (*concertpb.ListMyConcertsResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*concertpb.Concert
	for _, c := range f.concerts {
		out = append(out, c)
	}
	return &concertpb.ListMyConcertsResponse{Concerts: out}, nil
}

func TestSynchronizeScores_AllFourBidirectionalCasesAndAliasSurvival(t *testing.T) {
	workDir := t.TempDir()
	t.Chdir(workDir)

	db, err := localdb.NewDBManager(filepath.Join(workDir, "scores_sync.db"))
	if err != nil {
		t.Fatalf("NewDBManager: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	srcPDF := filepath.Join(workDir, "src.pdf")
	if err := os.WriteFile(srcPDF, []byte("%PDF-1.4\nLOCAL\n%%EOF\n"), 0644); err != nil {
		t.Fatalf("write src.pdf: %v", err)
	}
	scoresDir := filepath.Join(workDir, "scores")

	fakeSrv := newFakeScoreClient()

	// Seed Case 1: local soft-deleted score present on server
	idSoftDel, _ := db.AddScore("To Delete Locally", srcPDF)
	_ = db.SyncScoreFromServer(idSoftDel, "To Delete Locally", filepath.Join(scoresDir, idSoftDel+".pdf"), "chk-del", true)
	_ = db.MarkScoreDeleted(idSoftDel)
	fakeSrv.scores[idSoftDel] = &remoteScoreRecord{
		meta: &scorepb.Score{Id: idSoftDel, Name: "To Delete Locally", Checksum: "chk-del", FileExtension: ".pdf", IsOwner: true},
		data: []byte("%PDF-1.4\nDEL\n"),
	}

	// Seed Case 2a: offline created score (checksum == "", not on server)
	idOfflineNew, _ := db.AddScore("Offline New Piece", srcPDF)

	// Seed Case 2b: offline edited score (checksum == "", exists on server)
	idOfflineEdit, _ := db.AddScore("Before Edit", srcPDF)
	_ = db.SyncScoreFromServer(idOfflineEdit, "Before Edit", filepath.Join(scoresDir, idOfflineEdit+".pdf"), "chk-old", true)
	_ = db.UpdateScore(idOfflineEdit, "Offline Edited Title")
	fakeSrv.scores[idOfflineEdit] = &remoteScoreRecord{
		meta: &scorepb.Score{Id: idOfflineEdit, Name: "Before Edit", Checksum: "chk-old", FileExtension: ".pdf", IsOwner: true},
		data: []byte("%PDF-1.4\nOLD\n"),
	}

	// Seed Case 3: remote update on checksum mismatch WITH local_alias set + brand-new remote score
	idRemoteUpdate, _ := db.AddScore("Shared Score v1", srcPDF)
	_ = db.SyncScoreFromServer(idRemoteUpdate, "Shared Score v1", filepath.Join(scoresDir, idRemoteUpdate+".pdf"), "chk-v1", false)
	_ = db.SetScoreAlias(idRemoteUpdate, "My Violin Part")
	fakeSrv.scores[idRemoteUpdate] = &remoteScoreRecord{
		meta: &scorepb.Score{Id: idRemoteUpdate, Name: "Shared Score v2", Checksum: "chk-v2", FileExtension: ".pdf", IsOwner: false},
		data: []byte("%PDF-1.4\nREMOTE-V2\n%%EOF\n"),
	}
	fakeSrv.scores["remote-only-id"] = &remoteScoreRecord{
		meta: &scorepb.Score{Id: "remote-only-id", Name: "Cloud Only Score", Checksum: "chk-cloud", FileExtension: ".pdf", IsOwner: false},
		data: []byte("%PDF-1.4\nCLOUD\n%%EOF\n"),
	}

	// Seed Case 4: local synced score (checksum != "") removed on server
	idRemoteDeleted, _ := db.AddScore("Removed On Server", srcPDF)
	_ = db.SyncScoreFromServer(idRemoteDeleted, "Removed On Server", filepath.Join(scoresDir, idRemoteDeleted+".pdf"), "chk-gone", true)

	if err := network.SynchronizeScores(context.Background(), fakeSrv, db, scoresDir); err != nil {
		t.Fatalf("SynchronizeScores failed: %v", err)
	}

	// Verify Case 1: deleted on server and gone from local DB
	if _, ok := fakeSrv.scores[idSoftDel]; ok {
		t.Errorf("Case 1 failed: %s still exists on server", idSoftDel)
	}

	// Verify Case 2a & 2b: pushed to server
	if _, ok := fakeSrv.scores[idOfflineNew]; !ok {
		t.Errorf("Case 2a failed: offline new score not pushed to server")
	}
	if fakeSrv.scores[idOfflineEdit].meta.Name != "Offline Edited Title" {
		t.Errorf("Case 2b failed: server name=%q, want 'Offline Edited Title'", fakeSrv.scores[idOfflineEdit].meta.Name)
	}

	localScores, err := db.GetScores()
	if err != nil {
		t.Fatalf("GetScores: %v", err)
	}
	byID := make(map[string]localdb.Score)
	for _, s := range localScores {
		byID[s.ID] = s
	}

	// Verify Case 4: removed locally
	if _, exists := byID[idRemoteDeleted]; exists {
		t.Errorf("Case 4 failed: remotely deleted score %s still present locally", idRemoteDeleted)
	}

	// Verify Case 3 + LocalAlias survival
	upd, ok := byID[idRemoteUpdate]
	if !ok {
		t.Fatalf("Case 3 failed: %s missing locally", idRemoteUpdate)
	}
	if upd.Title != "Shared Score v2" || upd.Checksum != "chk-v2" {
		t.Errorf("Case 3 failed: got title=%q checksum=%q", upd.Title, upd.Checksum)
	}
	if upd.LocalAlias != "My Violin Part" || upd.DisplayTitle() != "My Violin Part" {
		t.Errorf("LocalAlias did not survive SynchronizeScores: got %+v", upd)
	}
	downloadedBytes, err := os.ReadFile(upd.FilePath)
	if err != nil || string(downloadedBytes) != "%PDF-1.4\nREMOTE-V2\n%%EOF\n" {
		t.Errorf("downloaded file mismatch: got %q err=%v", string(downloadedBytes), err)
	}

	if cloudScore, ok := byID["remote-only-id"]; !ok || cloudScore.Title != "Cloud Only Score" {
		t.Errorf("Case 3 new remote score missing: %+v", cloudScore)
	}
}

func TestSynchronizeConcerts_AllFourBidirectionalCasesAndAliasCustomTitleSurvival(t *testing.T) {
	workDir := t.TempDir()
	t.Chdir(workDir)

	db, err := localdb.NewDBManager(filepath.Join(workDir, "concerts_sync.db"))
	if err != nil {
		t.Fatalf("NewDBManager: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	fakeSrv := newFakeConcertClient()
	break10 := 10
	break15 := 15

	// Case 1: soft-deleted local concert
	idDel, _ := db.AddConcert("Delete Me", "Loc", "19:00", nil)
	_ = db.UpdateConcertChecksum(idDel, "chk-del")
	_ = db.MarkConcertDeleted(idDel)
	fakeSrv.concerts[idDel] = &concertpb.Concert{Id: idDel, Name: "Delete Me", Checksum: "chk-del"}

	// Case 2a: offline new concert
	idNew, _ := db.AddConcert("Offline New Concert", "Hall 1", "20:00", []localdb.SetlistItem{
		{BreakMin: &break10, CustomTitle: "Tea Break"},
	})

	// Case 2b: offline edited concert
	idEdit, _ := db.AddConcert("Old Concert Name", "Hall 2", "21:00", nil)
	_ = db.UpdateConcertChecksum(idEdit, "chk-old")
	_ = db.UpdateConcert(idEdit, "Edited Concert Name", "Hall 2B", "21:30", []localdb.SetlistItem{
		{BreakMin: &break15},
	})
	fakeSrv.concerts[idEdit] = &concertpb.Concert{Id: idEdit, Name: "Old Concert Name", Checksum: "chk-old"}

	// Case 3: remote checksum mismatch WITH LocalAlias + item CustomTitle preservation
	idRemoteUpd, _ := db.AddConcert("Shared Concert v1", "Stage A", "18:00", []localdb.SetlistItem{
		{BreakMin: &break15, CustomTitle: "My Local Break Label"},
	})
	_ = db.UpdateConcertChecksum(idRemoteUpd, "chk-c1")
	_ = db.SetConcertAlias(idRemoteUpd, "Friday Night Gig")
	bMinU32 := uint32(15)
	fakeSrv.concerts[idRemoteUpd] = &concertpb.Concert{
		Id:        idRemoteUpd,
		Name:      "Shared Concert v2",
		Location:  "Stage B",
		StartTime: "18:30",
		Checksum:  "chk-c2",
		Items: []*concertpb.ConcertItem{
			{Id: "item-srv-1", Order: 1, BreakMin: &bMinU32},
		},
	}

	// Case 4: local synced concert deleted on server
	idGone, _ := db.AddConcert("Gone From Cloud", "Stage Z", "17:00", nil)
	_ = db.UpdateConcertChecksum(idGone, "chk-gone")

	if err := network.SynchronizeConcerts(context.Background(), fakeSrv, db); err != nil {
		t.Fatalf("SynchronizeConcerts failed: %v", err)
	}

	if _, ok := fakeSrv.concerts[idDel]; ok {
		t.Errorf("Case 1 failed: %s still on server", idDel)
	}
	if _, ok := fakeSrv.concerts[idNew]; !ok {
		t.Errorf("Case 2a failed: %s not created on server", idNew)
	}
	if fakeSrv.concerts[idEdit].Name != "Edited Concert Name" {
		t.Errorf("Case 2b failed: server concert name=%q", fakeSrv.concerts[idEdit].Name)
	}

	concerts, err := db.GetConcerts()
	if err != nil {
		t.Fatalf("GetConcerts: %v", err)
	}
	byID := make(map[string]localdb.Concert)
	for _, c := range concerts {
		byID[c.ID] = c
	}

	if _, ok := byID[idGone]; ok {
		t.Errorf("Case 4 failed: remotely deleted concert %s still present locally", idGone)
	}

	upd, ok := byID[idRemoteUpd]
	if !ok {
		t.Fatalf("Case 3 failed: %s missing locally", idRemoteUpd)
	}
	if upd.Name != "Shared Concert v2" || upd.Checksum != "chk-c2" {
		t.Errorf("Case 3 failed: got name=%q checksum=%q", upd.Name, upd.Checksum)
	}
	if upd.LocalAlias != "Friday Night Gig" || upd.DisplayName() != "Friday Night Gig" {
		t.Errorf("concert LocalAlias lost after SynchronizeConcerts: %+v", upd)
	}
	if len(upd.Items) != 1 || upd.Items[0].CustomTitle != "My Local Break Label" {
		t.Errorf("concert item CustomTitle lost after SynchronizeConcerts: %+v", upd.Items)
	}
}

func TestSynchronizeConcerts_EditSetlistAndSharedAccountReceivesAllItems(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()

	dbA, err := localdb.NewDBManager(filepath.Join(dirA, "owner.db"))
	if err != nil {
		t.Fatalf("NewDBManager A: %v", err)
	}
	t.Cleanup(func() { _ = dbA.Close() })

	dbB, err := localdb.NewDBManager(filepath.Join(dirB, "shared.db"))
	if err != nil {
		t.Fatalf("NewDBManager B: %v", err)
	}
	t.Cleanup(func() { _ = dbB.Close() })

	fakeSrv := newFakeConcertClient()
	t.Chdir(dirA)
	srcPDF := filepath.Join(dirA, "piece.pdf")
	_ = os.WriteFile(srcPDF, []byte("%PDF-1.4\n%%EOF\n"), 0644)
	s1, _ := dbA.AddScore("Piece 1", srcPDF)
	s2, _ := dbA.AddScore("Piece 2", srcPDF)

	break10 := 10
	cid, err := dbA.AddConcert("Editable Setlist", "Hall", "19:30", []localdb.SetlistItem{
		{ScoreID: &s1},
		{BreakMin: &break10, CustomTitle: "First Break"},
		{ScoreID: &s2},
	})
	if err != nil {
		t.Fatalf("AddConcert: %v", err)
	}

	// Owner syncs initial 3-item concert
	if err := network.SynchronizeConcerts(context.Background(), fakeSrv, dbA); err != nil {
		t.Fatalf("initial sync A: %v", err)
	}
	if len(fakeSrv.concerts[cid].Items) != 3 {
		t.Fatalf("expected 3 items pushed atomically on CreateConcert, got %d", len(fakeSrv.concerts[cid].Items))
	}

	// Owner edits setlist locally: remove First Break, swap order [s2, s1]
	if err := dbA.UpdateConcert(cid, "Editable Setlist", "Hall", "19:30", []localdb.SetlistItem{
		{ScoreID: &s2},
		{ScoreID: &s1},
	}); err != nil {
		t.Fatalf("UpdateConcert: %v", err)
	}
	if err := network.SynchronizeConcerts(context.Background(), fakeSrv, dbA); err != nil {
		t.Fatalf("edit sync A: %v", err)
	}
	if len(fakeSrv.concerts[cid].Items) != 2 {
		t.Fatalf("expected exactly 2 items after edit (no duplicates), got %d", len(fakeSrv.concerts[cid].Items))
	}

	// Shared account B syncs from server -> receives both items (never 0)
	fakeSrv.concerts[cid].IsOwner = false
	fakeSrv.concerts[cid].CanEdit = false
	if err := network.SynchronizeConcerts(context.Background(), fakeSrv, dbB); err != nil {
		t.Fatalf("sync B: %v", err)
	}
	concertsB, err := dbB.GetConcerts()
	if err != nil || len(concertsB) != 1 {
		t.Fatalf("GetConcerts B: %+v err=%v", concertsB, err)
	}
	if len(concertsB[0].Items) != 2 {
		t.Fatalf("shared account B expected 2 items, got %d", len(concertsB[0].Items))
	}
	if concertsB[0].Items[0].ScoreID == nil || *concertsB[0].Items[0].ScoreID != s2 ||
		concertsB[0].Items[1].ScoreID == nil || *concertsB[0].Items[1].ScoreID != s1 {
		t.Errorf("shared account B got wrong item order: %+v", concertsB[0].Items)
	}
}
