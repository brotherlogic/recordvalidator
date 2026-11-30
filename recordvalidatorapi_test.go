package main

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	keystoreclient "github.com/brotherlogic/keystore/client"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	rcpb "github.com/brotherlogic/recordcollection/proto"
	pb "github.com/brotherlogic/recordvalidator/proto"
)

func TestBlankUpdate(t *testing.T) {
	s := InitTest()
	_, err := s.ClientUpdate(context.Background(), &rcpb.ClientUpdateRequest{})

	if err != nil {
		t.Errorf("Bad update: %v", err)
	}

	_, err = s.ClientUpdate(context.Background(), &rcpb.ClientUpdateRequest{InstanceId: 12})

	if err != nil {
		t.Errorf("Bad update: %v", err)
	}
}

func TestFailInit(t *testing.T) {
	s := InitTest()
	s.failLoadAll = true
	_, err := s.ClientUpdate(context.Background(), &rcpb.ClientUpdateRequest{})

	if err != nil {
		t.Errorf("Bad update: %v", err)
	}
}

func TestFailLoadUpdate(t *testing.T) {
	s := InitTest()
	s.failLoad = true
	_, err := s.ClientUpdate(context.Background(), &rcpb.ClientUpdateRequest{})

	if err == nil {
		t.Errorf("Bad update: %v", err)
	}
}

func TestMissingSG(t *testing.T) {
	s := InitTest()
	_, err := s.ClientUpdate(context.Background(), &rcpb.ClientUpdateRequest{})
	if err != nil {
		t.Errorf("Bad init update: %v", err)
	}
	s.sgs = []schemeGenerator{}
	_, err = s.ClientUpdate(context.Background(), &rcpb.ClientUpdateRequest{})
	if err != nil {
		t.Errorf("Bad update: %v", err)
	}
}

func TestFailRecordLooad(t *testing.T) {
	s := InitTest()
	_, err := s.ClientUpdate(context.Background(), &rcpb.ClientUpdateRequest{})

	if err != nil {
		t.Errorf("Bad update: %v", err)
	}

	s.failRecordLoad = true

	_, err = s.ClientUpdate(context.Background(), &rcpb.ClientUpdateRequest{InstanceId: 12})

	if err == nil {
		t.Errorf("Bad update: %v", err)
	}
}

type syncRecordClient struct {
	mu               sync.Mutex
	queryReqs        []*rcpb.QueryRecordsRequest
	getReqs          []*rcpb.GetRecordRequest
	updateReqs       []*rcpb.UpdateRecordRequest
	queryErr         error
	records          map[int64]*rcpb.Record
	getErrs          map[int64]error
	updateErrs       map[int64]error
	applyPreValidate bool
}

func newSyncRecordClient(records ...*rcpb.Record) *syncRecordClient {
	m := make(map[int64]*rcpb.Record, len(records))
	for _, r := range records {
		m[r.GetRelease().GetInstanceId()] = proto.Clone(r).(*rcpb.Record)
	}
	return &syncRecordClient{
		records:    m,
		getErrs:    make(map[int64]error),
		updateErrs: make(map[int64]error),
	}
}

func (c *syncRecordClient) QueryRecords(_ context.Context, in *rcpb.QueryRecordsRequest, _ ...grpc.CallOption) (*rcpb.QueryRecordsResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.queryReqs = append(c.queryReqs, proto.Clone(in).(*rcpb.QueryRecordsRequest))
	if c.queryErr != nil {
		return nil, c.queryErr
	}
	var ids []int64
	for id, rec := range c.records {
		if in.GetFolderId() == 0 || rec.GetRelease().GetFolderId() == in.GetFolderId() {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return &rcpb.QueryRecordsResponse{InstanceIds: ids}, nil
}

func (c *syncRecordClient) GetRecord(_ context.Context, in *rcpb.GetRecordRequest, _ ...grpc.CallOption) (*rcpb.GetRecordResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.getReqs = append(c.getReqs, proto.Clone(in).(*rcpb.GetRecordRequest))
	if err := c.getErrs[in.GetInstanceId()]; err != nil {
		return nil, err
	}
	rec, ok := c.records[in.GetInstanceId()]
	if !ok {
		return nil, status.Errorf(codes.OutOfRange, "record %d not found", in.GetInstanceId())
	}
	return &rcpb.GetRecordResponse{Record: proto.Clone(rec).(*rcpb.Record)}, nil
}

func (c *syncRecordClient) UpdateRecord(_ context.Context, in *rcpb.UpdateRecordRequest, _ ...grpc.CallOption) (*rcpb.UpdateRecordsResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.updateReqs = append(c.updateReqs, proto.Clone(in).(*rcpb.UpdateRecordRequest))
	iid := in.GetUpdate().GetRelease().GetInstanceId()
	if err := c.updateErrs[iid]; err != nil {
		return nil, err
	}
	if c.applyPreValidate {
		if rec, ok := c.records[iid]; ok && in.GetUpdate().GetMetadata().GetCategory() != rcpb.ReleaseMetadata_UNKNOWN {
			rec.Metadata.Category = in.GetUpdate().GetMetadata().GetCategory()
		}
	}
	return &rcpb.UpdateRecordsResponse{}, nil
}

func (c *syncRecordClient) setRecord(rec *rcpb.Record) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.records[rec.GetRelease().GetInstanceId()] = proto.Clone(rec).(*rcpb.Record)
}

func (c *syncRecordClient) deleteRecord(id int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.records, id)
}

func (c *syncRecordClient) mutateRecord(id int64, fn func(*rcpb.Record)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if rec, ok := c.records[id]; ok {
		fn(rec)
	}
}

func (c *syncRecordClient) setGetErr(id int64, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		delete(c.getErrs, id)
		return
	}
	c.getErrs[id] = err
}

func (c *syncRecordClient) setUpdateErr(id int64, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		delete(c.updateErrs, id)
		return
	}
	c.updateErrs[id] = err
}

func (c *syncRecordClient) lastUpdateReq() *rcpb.UpdateRecordRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.updateReqs) == 0 {
		return nil
	}
	return c.updateReqs[len(c.updateReqs)-1]
}

func newFillPackageScoreTestServer(t *testing.T, rc *syncRecordClient) *Server {
	t.Helper()
	s := Init()
	s.SkipLog = true
	s.SkipIssue = true
	s.test = true
	s.GoServer.KSclient = *keystoreclient.GetTestClient(t.TempDir())
	if err := s.GoServer.KSclient.Save(context.Background(), SCHEMES, &pb.Schemes{}); err != nil {
		t.Fatalf("failed to seed empty schemes: %v", err)
	}
	s.rcClient = rc
	return s
}

func mustGetScheme(t *testing.T, s *Server, name string) *pb.Scheme {
	t.Helper()
	resp, err := s.GetScheme(context.Background(), &pb.GetSchemeRequest{Name: name})
	if err != nil {
		t.Fatalf("GetScheme(%q) failed: %v", name, err)
	}
	return resp.GetScheme()
}

func assertSchemeSetInvariants(t *testing.T, sc *pb.Scheme) {
	t.Helper()
	seenPending := make(map[int64]bool, len(sc.GetInstanceIds()))
	for _, id := range sc.GetInstanceIds() {
		if seenPending[id] {
			t.Fatalf("duplicate id %d in InstanceIds: %v", id, sc.GetInstanceIds())
		}
		seenPending[id] = true
	}
	seenCompleted := make(map[int64]bool, len(sc.GetCompletedIds()))
	for _, id := range sc.GetCompletedIds() {
		if seenCompleted[id] {
			t.Fatalf("duplicate id %d in CompletedIds: %v", id, sc.GetCompletedIds())
		}
		if seenPending[id] {
			t.Fatalf("id %d present in both InstanceIds and CompletedIds", id)
		}
		seenCompleted[id] = true
	}
}

func TestInitRegistersFillPackageScore(t *testing.T) {
	s := Init()
	for _, sg := range s.sgs {
		if sg.name() == fillPackageScoreScheme {
			return
		}
	}
	t.Fatalf("Init() did not register %q in s.sgs", fillPackageScoreScheme)
}

func TestFillPackageScoreFirstUpdateInitAndPick(t *testing.T) {
	ctx := context.Background()
	rc := newSyncRecordClient(
		makeFillPackageScoreRecord(30, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 0, 100),
		makeFillPackageScoreRecord(20, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, -1, 0, 100),
		makeFillPackageScoreRecord(40, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 100, 100),
		makeFillPackageScoreRecord(50, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 200, 100),
		makeFillPackageScoreRecord(60, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 4, 50, 100),
	)
	s := newFillPackageScoreTestServer(t, rc)
	s.sgs = []schemeGenerator{&fillPackageScore{}}

	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 50}); err != nil {
		t.Fatalf("first ClientUpdate failed: %v", err)
	}

	sc := mustGetScheme(t, s, fillPackageScoreScheme)
	if !sc.GetActive() {
		t.Errorf("Active = false, want true")
	}
	if sc.GetCurrentPick() != 20 {
		t.Fatalf("CurrentPick = %d, want 20 (never-listened tie-broken by lowest instance_id)", sc.GetCurrentPick())
	}
	if !slices.Contains(sc.GetCompletedIds(), 60) || slices.Contains(sc.GetInstanceIds(), 60) {
		t.Errorf("record 60 should be in CompletedIds only: pending=%v completed=%v", sc.GetInstanceIds(), sc.GetCompletedIds())
	}
	assertSchemeSetInvariants(t, sc)

	up := rc.lastUpdateReq()
	if up == nil || up.GetUpdate().GetRelease().GetInstanceId() != 20 {
		t.Fatalf("expected UpdateRecord for 20, got %+v", up)
	}
	if gotCat := up.GetUpdate().GetMetadata().GetCategory(); gotCat != rcpb.ReleaseMetadata_PRE_VALIDATE {
		t.Errorf("UpdateRecord Category = %v, want PRE_VALIDATE", gotCat)
	}
	if gotBox := up.GetUpdate().GetMetadata().GetNewBoxState(); gotBox != rcpb.ReleaseMetadata_BOX_UNKNOWN {
		t.Errorf("UpdateRecord NewBoxState = %v, want BOX_UNKNOWN (unbox=false)", gotBox)
	}
}

func TestFillPackageScorePreValidateAndCompletionLifecycle(t *testing.T) {
	ctx := context.Background()
	rc := newSyncRecordClient(
		makeFillPackageScoreRecord(20, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 100, 100),
		makeFillPackageScoreRecord(30, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 200, 100),
	)
	rc.applyPreValidate = true
	s := newFillPackageScoreTestServer(t, rc)
	s.sgs = []schemeGenerator{&fillPackageScore{}}

	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 20}); err != nil {
		t.Fatalf("init ClientUpdate failed: %v", err)
	}
	if sc := mustGetScheme(t, s, fillPackageScoreScheme); sc.GetCurrentPick() != 20 {
		t.Fatalf("initial CurrentPick = %d, want 20", sc.GetCurrentPick())
	}

	// Score set to 4 while still PRE_VALIDATE must NOT complete or advance pick.
	rc.mutateRecord(20, func(r *rcpb.Record) {
		r.Metadata.Category = rcpb.ReleaseMetadata_PRE_VALIDATE
		r.Metadata.PackageScore = 4
	})
	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 20}); err != nil {
		t.Fatalf("ClientUpdate in PRE_VALIDATE failed: %v", err)
	}
	sc := mustGetScheme(t, s, fillPackageScoreScheme)
	if sc.GetCurrentPick() != 20 {
		t.Fatalf("CurrentPick changed to %d while in PRE_VALIDATE, want 20", sc.GetCurrentPick())
	}
	if !slices.Contains(sc.GetInstanceIds(), 20) || slices.Contains(sc.GetCompletedIds(), 20) {
		t.Fatalf("record 20 completed prematurely in PRE_VALIDATE: pending=%v completed=%v", sc.GetInstanceIds(), sc.GetCompletedIds())
	}

	// Exiting PRE_VALIDATE with package_score == 0 or -1 keeps record pending.
	for _, score := range []int32{0, -1} {
		rc.mutateRecord(20, func(r *rcpb.Record) {
			r.Metadata.Category = rcpb.ReleaseMetadata_IN_COLLECTION
			r.Metadata.PackageScore = score
		})
		if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 20}); err != nil {
			t.Fatalf("ClientUpdate with score=%d failed: %v", score, err)
		}
		sc = mustGetScheme(t, s, fillPackageScoreScheme)
		if sc.GetCurrentPick() != 20 {
			t.Fatalf("score=%d: CurrentPick = %d, want 20", score, sc.GetCurrentPick())
		}
		if !slices.Contains(sc.GetInstanceIds(), 20) || slices.Contains(sc.GetCompletedIds(), 20) {
			t.Fatalf("score=%d: record 20 should remain pending: pending=%v completed=%v", score, sc.GetInstanceIds(), sc.GetCompletedIds())
		}
	}

	// Exiting PRE_VALIDATE with package_score == 5 completes 20 and picks 30.
	rc.mutateRecord(20, func(r *rcpb.Record) {
		r.Metadata.Category = rcpb.ReleaseMetadata_IN_COLLECTION
		r.Metadata.PackageScore = 5
	})
	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 20}); err != nil {
		t.Fatalf("completion ClientUpdate failed: %v", err)
	}
	sc = mustGetScheme(t, s, fillPackageScoreScheme)
	if sc.GetCurrentPick() != 30 {
		t.Fatalf("CurrentPick = %d, want 30", sc.GetCurrentPick())
	}
	if slices.Contains(sc.GetInstanceIds(), 20) || !slices.Contains(sc.GetCompletedIds(), 20) {
		t.Fatalf("record 20 should move to CompletedIds: pending=%v completed=%v", sc.GetInstanceIds(), sc.GetCompletedIds())
	}
	if sc.GetCompleteDate()[20] <= 0 {
		t.Errorf("CompleteDate[20] = %d, want > 0", sc.GetCompleteDate()[20])
	}
	assertSchemeSetInvariants(t, sc)
}

func TestFillPackageScoreExternalCompletionUnpicked(t *testing.T) {
	ctx := context.Background()
	rc := newSyncRecordClient(
		makeFillPackageScoreRecord(20, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 100, 100),
		makeFillPackageScoreRecord(30, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 200, 100),
		makeFillPackageScoreRecord(40, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 300, 100),
	)
	s := newFillPackageScoreTestServer(t, rc)
	s.sgs = []schemeGenerator{&fillPackageScore{}}

	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 20}); err != nil {
		t.Fatalf("init ClientUpdate failed: %v", err)
	}
	if sc := mustGetScheme(t, s, fillPackageScoreScheme); sc.GetCurrentPick() != 20 {
		t.Fatalf("initial CurrentPick = %d, want 20", sc.GetCurrentPick())
	}

	// Unpicked record 30 gets scored externally -> persisted to CompletedIds without dropping pick 20.
	rc.mutateRecord(30, func(r *rcpb.Record) {
		r.Metadata.PackageScore = 3
	})
	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 30}); err != nil {
		t.Fatalf("external completion ClientUpdate failed: %v", err)
	}
	sc := mustGetScheme(t, s, fillPackageScoreScheme)
	if sc.GetCurrentPick() != 20 {
		t.Fatalf("CurrentPick = %d, want 20", sc.GetCurrentPick())
	}
	if slices.Contains(sc.GetInstanceIds(), 30) || !slices.Contains(sc.GetCompletedIds(), 30) {
		t.Fatalf("record 30 should be persisted in CompletedIds: pending=%v completed=%v", sc.GetInstanceIds(), sc.GetCompletedIds())
	}
	if _, ok := sc.GetOrderingV2()[30]; ok {
		t.Errorf("OrderingV2 still contains completed record 30")
	}

	// Complete 20 -> 30 must be skipped and 40 picked.
	rc.mutateRecord(20, func(r *rcpb.Record) {
		r.Metadata.PackageScore = 4
	})
	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 20}); err != nil {
		t.Fatalf("complete 20 ClientUpdate failed: %v", err)
	}
	sc = mustGetScheme(t, s, fillPackageScoreScheme)
	if sc.GetCurrentPick() != 40 {
		t.Fatalf("CurrentPick = %d, want 40 (skipping externally completed 30)", sc.GetCurrentPick())
	}
	assertSchemeSetInvariants(t, sc)
}

func TestFillPackageScoreIneligibleAndOutOfRange(t *testing.T) {
	ctx := context.Background()
	rc := newSyncRecordClient(
		makeFillPackageScoreRecord(10, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 100, 100),
		makeFillPackageScoreRecord(20, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 200, 100),
		makeFillPackageScoreRecord(30, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 300, 100),
		makeFillPackageScoreRecord(40, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 400, 100),
		makeFillPackageScoreRecord(50, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 500, 100),
		makeFillPackageScoreRecord(60, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 600, 100),
	)
	s := newFillPackageScoreTestServer(t, rc)
	s.sgs = []schemeGenerator{&fillPackageScore{}}

	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 10}); err != nil {
		t.Fatalf("init ClientUpdate failed: %v", err)
	}

	// Queued record 30 moves folder -> removed without entering CompletedIds.
	rc.mutateRecord(30, func(r *rcpb.Record) { r.Release.FolderId = 999999 })
	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 30}); err != nil {
		t.Fatalf("folder change ClientUpdate failed: %v", err)
	}
	// Queued record 40 changes format -> removed without entering CompletedIds.
	rc.mutateRecord(40, func(r *rcpb.Record) { r.Metadata.FiledUnder = rcpb.ReleaseMetadata_FILE_7_INCH })
	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 40}); err != nil {
		t.Fatalf("format change ClientUpdate failed: %v", err)
	}
	// Queued record 50 deleted upstream (OutOfRange) -> removed without entering CompletedIds.
	rc.deleteRecord(50)
	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 50}); err != nil {
		t.Fatalf("OutOfRange queued ClientUpdate failed: %v", err)
	}

	sc := mustGetScheme(t, s, fillPackageScoreScheme)
	for _, id := range []int64{30, 40, 50} {
		if slices.Contains(sc.GetInstanceIds(), id) || slices.Contains(sc.GetCompletedIds(), id) {
			t.Fatalf("ineligible/deleted queued id %d should be absent from both sets: pending=%v completed=%v", id, sc.GetInstanceIds(), sc.GetCompletedIds())
		}
	}
	if sc.GetCurrentPick() != 10 {
		t.Fatalf("CurrentPick = %d, want 10", sc.GetCurrentPick())
	}

	// Currently picked record 10 becomes SOLD_ARCHIVE -> removed without CompletedIds, repicks 20.
	rc.mutateRecord(10, func(r *rcpb.Record) { r.Metadata.Category = rcpb.ReleaseMetadata_SOLD_ARCHIVE })
	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 10}); err != nil {
		t.Fatalf("picked ineligible ClientUpdate failed: %v", err)
	}
	sc = mustGetScheme(t, s, fillPackageScoreScheme)
	if slices.Contains(sc.GetInstanceIds(), 10) || slices.Contains(sc.GetCompletedIds(), 10) {
		t.Fatalf("ineligible picked id 10 should be absent from both sets: pending=%v completed=%v", sc.GetInstanceIds(), sc.GetCompletedIds())
	}
	if sc.GetCurrentPick() != 20 {
		t.Fatalf("CurrentPick = %d, want 20", sc.GetCurrentPick())
	}

	// Currently picked record 20 deleted upstream (OutOfRange) -> removed without CompletedIds, repicks 60.
	rc.deleteRecord(20)
	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 20}); err != nil {
		t.Fatalf("OutOfRange picked ClientUpdate failed: %v", err)
	}
	sc = mustGetScheme(t, s, fillPackageScoreScheme)
	if slices.Contains(sc.GetInstanceIds(), 20) || slices.Contains(sc.GetCompletedIds(), 20) {
		t.Fatalf("deleted picked id 20 should be absent from both sets: pending=%v completed=%v", sc.GetInstanceIds(), sc.GetCompletedIds())
	}
	if sc.GetCurrentPick() != 60 {
		t.Fatalf("CurrentPick = %d, want 60", sc.GetCurrentPick())
	}
	assertSchemeSetInvariants(t, sc)
}

func TestFillPackageScoreClearedScoreRequeues(t *testing.T) {
	ctx := context.Background()
	rc := newSyncRecordClient(
		makeFillPackageScoreRecord(20, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 4, 100, 100),
	)
	s := newFillPackageScoreTestServer(t, rc)
	s.sgs = []schemeGenerator{&fillPackageScore{}}

	// Seed fill_package_score with empty InstanceIds and 20 already in CompletedIds.
	if err := s.GoServer.KSclient.Save(ctx, SCHEMES, &pb.Schemes{
		Schemes: []*pb.Scheme{{
			Name:         fillPackageScoreScheme,
			Active:       true,
			Order:        pb.Scheme_GIVEN_ORDER,
			StartTime:    time.Now().Unix(),
			CompletedIds: []int64{20},
			CompleteDate: map[int64]int64{20: time.Now().Unix()},
		}},
	}); err != nil {
		t.Fatalf("failed to seed schemes: %v", err)
	}

	// Clear package_score back to 0 and update last_listen_time to 500.
	rc.mutateRecord(20, func(r *rcpb.Record) {
		r.Metadata.PackageScore = 0
		r.Metadata.LastListenTime = 500
	})
	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 20}); err != nil {
		t.Fatalf("ClientUpdate failed: %v", err)
	}

	sc := mustGetScheme(t, s, fillPackageScoreScheme)
	if slices.Contains(sc.GetCompletedIds(), 20) {
		t.Errorf("record 20 still in CompletedIds after score cleared: %v", sc.GetCompletedIds())
	}
	if _, ok := sc.GetCompleteDate()[20]; ok {
		t.Errorf("CompleteDate[20] not deleted when requeued")
	}
	if !slices.Contains(sc.GetInstanceIds(), 20) {
		t.Fatalf("record 20 not requeued in InstanceIds: %v", sc.GetInstanceIds())
	}
	if got := sc.GetOrderingV2()[20]; got != 500 {
		t.Errorf("OrderingV2[20] = %v, want 500", got)
	}
	if sc.GetCurrentPick() != 20 {
		t.Errorf("CurrentPick = %d, want 20", sc.GetCurrentPick())
	}
	assertSchemeSetInvariants(t, sc)
}

func TestFillPackageScoreTransientRepickFailureRecovers(t *testing.T) {
	for _, tc := range []struct {
		name      string
		injectErr func(*syncRecordClient)
		clearErr  func(*syncRecordClient)
	}{
		{
			name: "transient GetRecord error",
			injectErr: func(rc *syncRecordClient) {
				rc.setGetErr(20, status.Error(codes.Unavailable, "transient get failure"))
			},
			clearErr: func(rc *syncRecordClient) {
				rc.setGetErr(20, nil)
			},
		},
		{
			name: "transient UpdateRecord error",
			injectErr: func(rc *syncRecordClient) {
				rc.setUpdateErr(20, status.Error(codes.Unavailable, "transient update failure"))
			},
			clearErr: func(rc *syncRecordClient) {
				rc.setUpdateErr(20, nil)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			rc := newSyncRecordClient(
				makeFillPackageScoreRecord(10, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 100, 100),
				makeFillPackageScoreRecord(20, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 200, 100),
				makeFillPackageScoreRecord(30, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 300, 100),
			)
			s := newFillPackageScoreTestServer(t, rc)
			s.sgs = []schemeGenerator{&fillPackageScore{}}

			if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 10}); err != nil {
				t.Fatalf("init ClientUpdate failed: %v", err)
			}

			// Complete 10 while repick of 20 hits a transient error.
			rc.mutateRecord(10, func(r *rcpb.Record) { r.Metadata.PackageScore = 5 })
			tc.injectErr(rc)

			if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 10}); err == nil {
				t.Fatalf("expected error from ClientUpdate during transient repick failure")
			}

			sc := mustGetScheme(t, s, fillPackageScoreScheme)
			if sc.GetCurrentPick() != 0 {
				t.Errorf("CurrentPick = %d, want 0 after failed repick", sc.GetCurrentPick())
			}
			if !slices.Contains(sc.GetCompletedIds(), 10) || slices.Contains(sc.GetInstanceIds(), 10) {
				t.Errorf("completed record 10 cleanup not persisted: pending=%v completed=%v", sc.GetInstanceIds(), sc.GetCompletedIds())
			}
			if !slices.Contains(sc.GetInstanceIds(), 20) {
				t.Errorf("candidate 20 dropped during transient failure: %v", sc.GetInstanceIds())
			}
			assertSchemeSetInvariants(t, sc)

			// Clear error and send another update -> must recover and pick 20 (not skip to 30).
			tc.clearErr(rc)
			if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 30}); err != nil {
				t.Fatalf("recovery ClientUpdate failed: %v", err)
			}
			sc = mustGetScheme(t, s, fillPackageScoreScheme)
			if sc.GetCurrentPick() != 20 {
				t.Fatalf("recovered CurrentPick = %d, want 20", sc.GetCurrentPick())
			}
			assertSchemeSetInvariants(t, sc)
		})
	}
}

func TestFillPackageScoreForceAndGetScheme(t *testing.T) {
	ctx := context.Background()
	rc := newSyncRecordClient(
		makeFillPackageScoreRecord(10, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 100, 100),
		makeFillPackageScoreRecord(20, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 200, 100),
		makeFillPackageScoreRecord(99, 999999, rcpb.ReleaseMetadata_FILE_7_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 50, 100),
	)
	s := newFillPackageScoreTestServer(t, rc)
	s.sgs = []schemeGenerator{&fillPackageScore{}}

	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 10}); err != nil {
		t.Fatalf("init ClientUpdate failed: %v", err)
	}

	respByID, err := s.GetScheme(ctx, &pb.GetSchemeRequest{InstanceId: 10})
	if err != nil {
		t.Fatalf("GetScheme by InstanceId failed: %v", err)
	}
	if respByID.GetScheme().GetName() != fillPackageScoreScheme || respByID.GetScheme().GetCurrentPick() != 10 {
		t.Fatalf("unexpected GetScheme(10): %+v", respByID.GetScheme())
	}

	if _, err := s.Force(ctx, &pb.ForceRequest{Name: fillPackageScoreScheme}); err != nil {
		t.Fatalf("Force failed: %v", err)
	}
	if sc := mustGetScheme(t, s, fillPackageScoreScheme); sc.GetCurrentPick() != 0 {
		t.Fatalf("CurrentPick after Force = %d, want 0", sc.GetCurrentPick())
	}

	// Subsequent ClientUpdate for an unrelated record triggers repick.
	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 99}); err != nil {
		t.Fatalf("post-Force ClientUpdate failed: %v", err)
	}
	if sc := mustGetScheme(t, s, fillPackageScoreScheme); sc.GetCurrentPick() != 10 {
		t.Fatalf("CurrentPick after post-Force ClientUpdate = %d, want 10", sc.GetCurrentPick())
	}
}

func TestFillPackageScoreConcurrency(t *testing.T) {
	ctx := context.Background()
	var recs []*rcpb.Record
	for i := int64(1); i <= 8; i++ {
		recs = append(recs, makeFillPackageScoreRecord(i, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, i*100, 100))
	}
	rc := newSyncRecordClient(recs...)
	s := newFillPackageScoreTestServer(t, rc)
	s.sgs = []schemeGenerator{&fillPackageScore{}}

	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 1}); err != nil {
		t.Fatalf("seed ClientUpdate failed: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 128)
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for step := 0; step < 10; step++ {
				id := int64((worker+step)%8 + 1)
				if step%4 == 0 {
					rc.mutateRecord(id, func(r *rcpb.Record) {
						if (worker+step)%2 == 0 {
							r.Metadata.PackageScore = 4
						} else {
							r.Metadata.PackageScore = 0
						}
					})
				}
				if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: id}); err != nil {
					errs <- err
					return
				}
				if step%5 == 0 {
					if _, err := s.Force(ctx, &pb.ForceRequest{Name: fillPackageScoreScheme}); err != nil {
						errs <- err
						return
					}
				}
				if _, err := s.GetScheme(ctx, &pb.GetSchemeRequest{Name: fillPackageScoreScheme}); err != nil {
					errs <- err
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent RPC returned error: %v", err)
	}

	sc := mustGetScheme(t, s, fillPackageScoreScheme)
	assertSchemeSetInvariants(t, sc)
}

func TestFillPackageScoreCoexistence(t *testing.T) {
	ctx := context.Background()
	r1 := makeFillPackageScoreRecord(1, 999999, rcpb.ReleaseMetadata_FILE_7_INCH, rcpb.ReleaseMetadata_SOLD_ARCHIVE, 0, 10, 100)
	r2 := makeFillPackageScoreRecord(2, 999999, rcpb.ReleaseMetadata_FILE_7_INCH, rcpb.ReleaseMetadata_SOLD_ARCHIVE, 0, 20, 100)
	r3 := makeFillPackageScoreRecord(3, 999999, rcpb.ReleaseMetadata_FILE_7_INCH, rcpb.ReleaseMetadata_SOLD_ARCHIVE, 0, 30, 100)
	r20 := makeFillPackageScoreRecord(20, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 100, 100)
	r20.Metadata.BoxState = rcpb.ReleaseMetadata_IN_THE_BOX
	r20.Release.FormatQuantity = 2
	r30 := makeFillPackageScoreRecord(30, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 200, 100)
	r30.Metadata.BoxState = rcpb.ReleaseMetadata_IN_THE_BOX
	r30.Release.FormatQuantity = 2

	rc := newSyncRecordClient(r1, r2, r3, r20, r30)
	s := newFillPackageScoreTestServer(t, rc)

	seed := &pb.Schemes{
		Schemes: []*pb.Scheme{
			{Name: "keepers", Active: true, CurrentPick: 901, InstanceIds: []int64{901, 902}, CompletedIds: []int64{903}},
			{Name: "very_old_twelves", Active: true, CurrentPick: 904, InstanceIds: []int64{904}, CompletedIds: []int64{905}},
			{Name: "keepers_single", Active: true, CurrentPick: 906, InstanceIds: []int64{906}, CompletedIds: []int64{907}},
			{Name: "keepers_12_single", Active: true, CurrentPick: 908, InstanceIds: []int64{908}, CompletedIds: []int64{909}},
			{Name: "old_age", Active: false, CurrentPick: 910, InstanceIds: []int64{910}},
		},
	}
	if err := s.GoServer.KSclient.Save(ctx, SCHEMES, seed); err != nil {
		t.Fatalf("failed to seed legacy schemes: %v", err)
	}

	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 20}); err != nil {
		t.Fatalf("ClientUpdate failed: %v", err)
	}

	for _, name := range []string{"keepers", "very_old_twelves", "keepers_single", "keepers_12_single", fillPackageScoreScheme} {
		sc := mustGetScheme(t, s, name)
		if !sc.GetActive() {
			t.Errorf("scheme %q Active = false, want true", name)
		}
	}
	if sc := mustGetScheme(t, s, "old_age"); sc.GetActive() {
		t.Errorf("inactive scheme old_age became Active = true")
	}
	if sc := mustGetScheme(t, s, "keepers"); sc.GetCurrentPick() != 901 || !slices.Equal(sc.GetInstanceIds(), []int64{901, 902}) {
		t.Errorf("keepers was mutated: %+v", sc)
	}
	if sc := mustGetScheme(t, s, fillPackageScoreScheme); sc.GetCurrentPick() != 20 {
		t.Errorf("fill_package_score CurrentPick = %d, want 20", sc.GetCurrentPick())
	}
}

func TestFillPackageScoreRecordMoverValidationTransit(t *testing.T) {
	ctx := context.Background()
	r1 := makeFillPackageScoreRecord(492763468, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 1689374747, 100)
	r1.Metadata.GoalFolder = twelveInchFolderID
	r2 := makeFillPackageScoreRecord(781356910, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 1690741887, 100)
	r2.Metadata.GoalFolder = twelveInchFolderID

	rc := newSyncRecordClient(r1, r2)
	rc.applyPreValidate = true
	s := newFillPackageScoreTestServer(t, rc)
	s.sgs = []schemeGenerator{&fillPackageScore{}}

	// 1. First ClientUpdate initializes fill_package_score and picks 492763468.
	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 492763468}); err != nil {
		t.Fatalf("init ClientUpdate failed: %v", err)
	}
	sc := mustGetScheme(t, s, fillPackageScoreScheme)
	if sc.GetCurrentPick() != 492763468 {
		t.Fatalf("initial CurrentPick = %d, want 492763468", sc.GetCurrentPick())
	}
	assertSchemeSetInvariants(t, sc)

	// 2. Move 492763468 to cleaning pile (3386035).
	rc.mutateRecord(492763468, func(r *rcpb.Record) {
		r.Release.FolderId = 3386035
	})
	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 492763468}); err != nil {
		t.Fatalf("cleaning pile ClientUpdate failed: %v", err)
	}
	sc = mustGetScheme(t, s, fillPackageScoreScheme)
	if sc.GetCurrentPick() != 492763468 {
		t.Fatalf("CurrentPick after cleaning pile move = %d, want 492763468", sc.GetCurrentPick())
	}
	if !slices.Contains(sc.GetInstanceIds(), 492763468) || slices.Contains(sc.GetCompletedIds(), 492763468) {
		t.Fatalf("record 492763468 state wrong in cleaning pile: pending=%v completed=%v", sc.GetInstanceIds(), sc.GetCompletedIds())
	}
	assertSchemeSetInvariants(t, sc)

	// 3. Move 492763468 to VALIDATING 12 (7651472).
	rc.mutateRecord(492763468, func(r *rcpb.Record) {
		r.Release.FolderId = 7651472
	})
	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 492763468}); err != nil {
		t.Fatalf("VALIDATING 12 ClientUpdate failed: %v", err)
	}
	sc = mustGetScheme(t, s, fillPackageScoreScheme)
	if sc.GetCurrentPick() != 492763468 {
		t.Fatalf("CurrentPick after VALIDATING 12 move = %d, want 492763468", sc.GetCurrentPick())
	}
	if !slices.Contains(sc.GetInstanceIds(), 492763468) || slices.Contains(sc.GetCompletedIds(), 492763468) {
		t.Fatalf("record 492763468 state wrong in VALIDATING 12: pending=%v completed=%v", sc.GetInstanceIds(), sc.GetCompletedIds())
	}
	assertSchemeSetInvariants(t, sc)

	// 4. Set PackageScore = 4 while still PRE_VALIDATE in 7651472.
	rc.mutateRecord(492763468, func(r *rcpb.Record) {
		r.Metadata.PackageScore = 4
	})
	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 492763468}); err != nil {
		t.Fatalf("scored PRE_VALIDATE ClientUpdate failed: %v", err)
	}
	sc = mustGetScheme(t, s, fillPackageScoreScheme)
	if sc.GetCurrentPick() != 492763468 {
		t.Fatalf("CurrentPick changed to %d while still PRE_VALIDATE, want 492763468", sc.GetCurrentPick())
	}
	if !slices.Contains(sc.GetInstanceIds(), 492763468) || slices.Contains(sc.GetCompletedIds(), 492763468) {
		t.Fatalf("record 492763468 completed prematurely in PRE_VALIDATE: pending=%v completed=%v", sc.GetInstanceIds(), sc.GetCompletedIds())
	}
	assertSchemeSetInvariants(t, sc)

	// 5. Transition Category = VALIDATE while still in 7651472.
	rc.mutateRecord(492763468, func(r *rcpb.Record) {
		r.Metadata.Category = rcpb.ReleaseMetadata_VALIDATE
	})
	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 492763468}); err != nil {
		t.Fatalf("VALIDATE ClientUpdate failed: %v", err)
	}
	sc = mustGetScheme(t, s, fillPackageScoreScheme)
	if sc.GetCurrentPick() != 781356910 {
		t.Fatalf("CurrentPick after VALIDATE = %d, want 781356910", sc.GetCurrentPick())
	}
	if slices.Contains(sc.GetInstanceIds(), 492763468) || !slices.Contains(sc.GetCompletedIds(), 492763468) {
		t.Fatalf("record 492763468 should move to CompletedIds: pending=%v completed=%v", sc.GetInstanceIds(), sc.GetCompletedIds())
	}
	if sc.GetCompleteDate()[492763468] <= 0 {
		t.Errorf("CompleteDate[492763468] = %d, want > 0", sc.GetCompleteDate()[492763468])
	}
	assertSchemeSetInvariants(t, sc)

	// 6. Transition 492763468 to IN_COLLECTION in 7651472 and then back to 242017 -> idempotent.
	rc.mutateRecord(492763468, func(r *rcpb.Record) {
		r.Metadata.Category = rcpb.ReleaseMetadata_IN_COLLECTION
	})
	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 492763468}); err != nil {
		t.Fatalf("IN_COLLECTION in 7651472 ClientUpdate failed: %v", err)
	}
	sc = mustGetScheme(t, s, fillPackageScoreScheme)
	if sc.GetCurrentPick() != 781356910 || slices.Contains(sc.GetInstanceIds(), 492763468) || !slices.Contains(sc.GetCompletedIds(), 492763468) {
		t.Fatalf("unexpected state after IN_COLLECTION in 7651472: pick=%d pending=%v completed=%v", sc.GetCurrentPick(), sc.GetInstanceIds(), sc.GetCompletedIds())
	}
	assertSchemeSetInvariants(t, sc)

	rc.mutateRecord(492763468, func(r *rcpb.Record) {
		r.Release.FolderId = twelveInchFolderID
	})
	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 492763468}); err != nil {
		t.Fatalf("move back to 242017 ClientUpdate failed: %v", err)
	}
	sc = mustGetScheme(t, s, fillPackageScoreScheme)
	if sc.GetCurrentPick() != 781356910 || slices.Contains(sc.GetInstanceIds(), 492763468) || !slices.Contains(sc.GetCompletedIds(), 492763468) {
		t.Fatalf("unexpected state after move back to 242017: pick=%d pending=%v completed=%v", sc.GetCurrentPick(), sc.GetInstanceIds(), sc.GetCompletedIds())
	}
	assertSchemeSetInvariants(t, sc)

	// 7. Move 781356910 to 7651472 (PRE_VALIDATE), then directly to IN_COLLECTION with PackageScore = 5.
	rc.mutateRecord(781356910, func(r *rcpb.Record) {
		r.Release.FolderId = 7651472
	})
	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 781356910}); err != nil {
		t.Fatalf("781356910 PRE_VALIDATE in 7651472 ClientUpdate failed: %v", err)
	}
	rc.mutateRecord(781356910, func(r *rcpb.Record) {
		r.Metadata.Category = rcpb.ReleaseMetadata_IN_COLLECTION
		r.Metadata.PackageScore = 5
	})
	if _, err := s.ClientUpdate(ctx, &rcpb.ClientUpdateRequest{InstanceId: 781356910}); err != nil {
		t.Fatalf("781356910 direct IN_COLLECTION completion ClientUpdate failed: %v", err)
	}
	sc = mustGetScheme(t, s, fillPackageScoreScheme)
	if sc.GetCurrentPick() != 0 {
		t.Fatalf("CurrentPick after all completed = %d, want 0", sc.GetCurrentPick())
	}
	if len(sc.GetInstanceIds()) != 0 || !slices.Contains(sc.GetCompletedIds(), 781356910) {
		t.Fatalf("expected 781356910 completed and InstanceIds empty: pending=%v completed=%v", sc.GetInstanceIds(), sc.GetCompletedIds())
	}
	assertSchemeSetInvariants(t, sc)
}
