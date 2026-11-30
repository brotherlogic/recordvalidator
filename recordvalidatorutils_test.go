package main

import (
	"context"
	"slices"
	"strings"
	"testing"

	keystoreclient "github.com/brotherlogic/keystore/client"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	gdpb "github.com/brotherlogic/godiscogs/proto"
	rcpb "github.com/brotherlogic/recordcollection/proto"
	pb "github.com/brotherlogic/recordvalidator/proto"
)

func InitTest() *Server {
	s := Init()
	s.SkipLog = true
	s.SkipIssue = true
	s.test = true

	s.GoServer.KSclient = *keystoreclient.GetTestClient("./testing")
	s.GoServer.KSclient.Save(context.Background(), SCHEMES, &pb.Schemes{})

	return s
}

func TestInitSchemeFailLoadRecord(t *testing.T) {
	s := InitTest()
	s.failRecordLoad = true

	_, err := s.initScheme(context.Background(), &keeperScheme{})
	if err == nil {
		t.Errorf("Should have failed")
	}
}

func TestRepick(t *testing.T) {
	s := InitTest()
	scheme := &pb.Scheme{
		InstanceIds: []int64{1, 2, 3},
		CurrentPick: 1,
	}

	s.repick(context.Background(), scheme)

	if scheme.CurrentPick == 2 {
		t.Errorf("Did not do a repick")
	}
}

type scriptedRecordClient struct {
	queryReqs  []*rcpb.QueryRecordsRequest
	getReqs    []*rcpb.GetRecordRequest
	updateReqs []*rcpb.UpdateRecordRequest

	queryResp        *rcpb.QueryRecordsResponse
	queryErr         error
	records          map[int64]*rcpb.Record
	getErrs          map[int64]error
	defaultGetErr    error
	updateErrs       map[int64]error
	defaultUpdateErr error
}

func (f *scriptedRecordClient) QueryRecords(ctx context.Context, in *rcpb.QueryRecordsRequest, opts ...grpc.CallOption) (*rcpb.QueryRecordsResponse, error) {
	f.queryReqs = append(f.queryReqs, in)
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	if f.queryResp != nil {
		return f.queryResp, nil
	}
	return &rcpb.QueryRecordsResponse{}, nil
}

func (f *scriptedRecordClient) GetRecord(ctx context.Context, in *rcpb.GetRecordRequest, opts ...grpc.CallOption) (*rcpb.GetRecordResponse, error) {
	f.getReqs = append(f.getReqs, in)
	if err := f.getErrs[in.GetInstanceId()]; err != nil {
		return nil, err
	}
	if f.defaultGetErr != nil {
		return nil, f.defaultGetErr
	}
	rec, ok := f.records[in.GetInstanceId()]
	if !ok {
		return nil, status.Errorf(codes.OutOfRange, "record %d not found", in.GetInstanceId())
	}
	return &rcpb.GetRecordResponse{Record: rec}, nil
}

func (f *scriptedRecordClient) UpdateRecord(ctx context.Context, in *rcpb.UpdateRecordRequest, opts ...grpc.CallOption) (*rcpb.UpdateRecordsResponse, error) {
	f.updateReqs = append(f.updateReqs, in)
	iid := in.GetUpdate().GetRelease().GetInstanceId()
	if err := f.updateErrs[iid]; err != nil {
		return nil, err
	}
	if f.defaultUpdateErr != nil {
		return nil, f.defaultUpdateErr
	}
	return &rcpb.UpdateRecordsResponse{}, nil
}

func makeFillPackageScoreRecord(id int64, folderID int32, filedUnder rcpb.ReleaseMetadata_FileSize, cat rcpb.ReleaseMetadata_Category, pkgScore int32, lastListen int64, dateArrived int64) *rcpb.Record {
	return &rcpb.Record{
		Release: &gdpb.Release{
			InstanceId: id,
			FolderId:   folderID,
		},
		Metadata: &rcpb.ReleaseMetadata{
			FiledUnder:     filedUnder,
			Category:       cat,
			PackageScore:   pkgScore,
			LastListenTime: lastListen,
			DateArrived:    dateArrived,
		},
	}
}

func TestSetAndOrderHelpers(t *testing.T) {
	t.Run("removeID", func(t *testing.T) {
		got, changed := removeID([]int64{1, 2, 3}, 2)
		if !changed || !slices.Equal(got, []int64{1, 3}) {
			t.Fatalf("removeID single = (%v, %v), want ([1 3], true)", got, changed)
		}

		got, changed = removeID([]int64{2, 1, 2, 3, 2}, 2)
		if !changed || !slices.Equal(got, []int64{1, 3}) {
			t.Fatalf("removeID duplicates = (%v, %v), want ([1 3], true)", got, changed)
		}

		got, changed = removeID([]int64{1, 3}, 9)
		if changed || !slices.Equal(got, []int64{1, 3}) {
			t.Fatalf("removeID absent = (%v, %v), want ([1 3], false)", got, changed)
		}

		got, changed = removeID(nil, 9)
		if changed || len(got) != 0 {
			t.Fatalf("removeID nil = (%v, %v), want ([], false)", got, changed)
		}
	})

	t.Run("addUniqueID", func(t *testing.T) {
		got, changed := addUniqueID(nil, 10)
		if !changed || !slices.Equal(got, []int64{10}) {
			t.Fatalf("addUniqueID nil = (%v, %v), want ([10], true)", got, changed)
		}

		got, changed = addUniqueID(got, 20)
		if !changed || !slices.Equal(got, []int64{10, 20}) {
			t.Fatalf("addUniqueID append = (%v, %v), want ([10 20], true)", got, changed)
		}

		got, changed = addUniqueID(got, 10)
		if changed || !slices.Equal(got, []int64{10, 20}) {
			t.Fatalf("addUniqueID existing = (%v, %v), want ([10 20], false)", got, changed)
		}
	})

	t.Run("orderValue", func(t *testing.T) {
		sc := &pb.Scheme{
			Ordering:   map[int64]float32{1: 500, 2: 999},
			OrderingV2: map[int64]float64{2: 0, 3: 1700000001},
		}

		if got := orderValue(sc, 2); got != 0 {
			t.Errorf("orderValue explicit zero in OrderingV2 = %v, want 0", got)
		}
		if got := orderValue(sc, 3); got != 1700000001 {
			t.Errorf("orderValue OrderingV2 = %v, want 1700000001", got)
		}
		if got := orderValue(sc, 1); got != 500 {
			t.Errorf("orderValue fallback Ordering = %v, want 500", got)
		}
		if got := orderValue(sc, 4); got != 0 {
			t.Errorf("orderValue absent = %v, want 0", got)
		}
		if got := orderValue(nil, 1); got != 0 {
			t.Errorf("orderValue nil scheme = %v, want 0", got)
		}
	})
}

func TestInitFillPackageScore(t *testing.T) {
	t.Run("queries twelveInchFolderID and partitions records", func(t *testing.T) {
		s := InitTest()
		fc := &scriptedRecordClient{
			queryResp: &rcpb.QueryRecordsResponse{
				InstanceIds: []int64{10, 10, 20, 30, 40, 50, 60, 20},
			},
			records: map[int64]*rcpb.Record{
				// Pending eligible (unrated, never listened)
				10: makeFillPackageScoreRecord(10, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, -1, 0, 100),
				// Already completed eligible (should go ONLY into CompletedIds)
				20: makeFillPackageScoreRecord(20, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 4, 1700000010, 100),
				// Pending eligible (PRE_VALIDATE even with score > 0)
				30: makeFillPackageScoreRecord(30, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_PRE_VALIDATE, 5, 1700000001, 100),
				// Ineligible: wrong folder
				40: makeFillPackageScoreRecord(40, 267116, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 0, 100),
				// Ineligible: non-12-inch
				50: makeFillPackageScoreRecord(50, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_7_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 0, 100),
				// Ineligible: SOLD_ARCHIVE
				60: makeFillPackageScoreRecord(60, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_SOLD_ARCHIVE, 0, 0, 100),
			},
		}
		s.rcClient = fc

		sc, err := s.initScheme(context.Background(), &fillPackageScore{})
		if err != nil {
			t.Fatalf("initScheme returned unexpected error: %v", err)
		}
		if len(fc.queryReqs) != 1 || fc.queryReqs[0].GetFolderId() != twelveInchFolderID {
			t.Fatalf("QueryRecords requests = %+v, want single query for FolderId %d", fc.queryReqs, twelveInchFolderID)
		}
		if sc.GetName() != fillPackageScoreScheme || sc.GetOrder() != pb.Scheme_GIVEN_ORDER || !sc.GetActive() || sc.GetStartTime() == 0 {
			t.Fatalf("unexpected scheme metadata: %+v", sc)
		}
		if sc.CompleteDate == nil || sc.OrderingV2 == nil {
			t.Fatalf("expected non-nil CompleteDate and OrderingV2 maps")
		}
		if !slices.Equal(sc.GetInstanceIds(), []int64{10, 30}) {
			t.Errorf("InstanceIds = %v, want [10 30]", sc.GetInstanceIds())
		}
		if !slices.Equal(sc.GetCompletedIds(), []int64{20}) {
			t.Errorf("CompletedIds = %v, want [20]", sc.GetCompletedIds())
		}
		if sc.GetCompleteDate()[20] == 0 {
			t.Errorf("expected CompleteDate[20] > 0")
		}
		if got := sc.GetOrderingV2()[10]; got != 0 {
			t.Errorf("OrderingV2[10] = %v, want 0", got)
		}
		if got := sc.GetOrderingV2()[30]; got != 1700000001 {
			t.Errorf("OrderingV2[30] = %v, want 1700000001", got)
		}
	})

	t.Run("empty folder initializes cleanly", func(t *testing.T) {
		s := InitTest()
		s.rcClient = &scriptedRecordClient{
			queryResp: &rcpb.QueryRecordsResponse{},
		}

		sc, err := s.initScheme(context.Background(), &fillPackageScore{})
		if err != nil {
			t.Fatalf("initScheme on empty folder returned error: %v", err)
		}
		if len(sc.GetInstanceIds()) != 0 || len(sc.GetCompletedIds()) != 0 {
			t.Errorf("expected empty InstanceIds and CompletedIds, got %v / %v", sc.GetInstanceIds(), sc.GetCompletedIds())
		}
		if sc.CompleteDate == nil || sc.OrderingV2 == nil {
			t.Errorf("expected non-nil CompleteDate and OrderingV2")
		}
	})

	t.Run("skips OutOfRange individual records", func(t *testing.T) {
		s := InitTest()
		s.rcClient = &scriptedRecordClient{
			queryResp: &rcpb.QueryRecordsResponse{InstanceIds: []int64{10, 99, 20}},
			records: map[int64]*rcpb.Record{
				10: makeFillPackageScoreRecord(10, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 50, 100),
				20: makeFillPackageScoreRecord(20, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 3, 60, 100),
			},
			getErrs: map[int64]error{
				99: status.Error(codes.OutOfRange, "deleted"),
			},
		}

		sc, err := s.initScheme(context.Background(), &fillPackageScore{})
		if err != nil {
			t.Fatalf("initScheme returned unexpected error on OutOfRange: %v", err)
		}
		if !slices.Equal(sc.GetInstanceIds(), []int64{10}) || !slices.Equal(sc.GetCompletedIds(), []int64{20}) {
			t.Errorf("got InstanceIds=%v CompletedIds=%v, want [10] / [20]", sc.GetInstanceIds(), sc.GetCompletedIds())
		}
	})

	t.Run("aborts on QueryRecords error", func(t *testing.T) {
		s := InitTest()
		s.rcClient = &scriptedRecordClient{
			queryErr: status.Error(codes.Unavailable, "query failed"),
		}

		sc, err := s.initScheme(context.Background(), &fillPackageScore{})
		if err == nil || sc != nil {
			t.Fatalf("expected nil scheme and error, got (%v, %v)", sc, err)
		}
	})

	t.Run("aborts on transient GetRecord error", func(t *testing.T) {
		s := InitTest()
		s.rcClient = &scriptedRecordClient{
			queryResp: &rcpb.QueryRecordsResponse{InstanceIds: []int64{10, 20}},
			records: map[int64]*rcpb.Record{
				10: makeFillPackageScoreRecord(10, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 50, 100),
			},
			getErrs: map[int64]error{
				20: status.Error(codes.Unavailable, "transient error"),
			},
		}

		sc, err := s.initScheme(context.Background(), &fillPackageScore{})
		if err == nil || sc != nil {
			t.Fatalf("expected nil scheme and error, got (%v, %v)", sc, err)
		}
	})
}

func TestRepickFillPackageScore(t *testing.T) {
	t.Run("orders never-listened first, preserves 1s precision, tie-breaks by instance_id, and triggers standard validation", func(t *testing.T) {
		s := InitTest()
		fc := &scriptedRecordClient{
			records: map[int64]*rcpb.Record{
				40: makeFillPackageScoreRecord(40, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 1700000002, 100),
				30: makeFillPackageScoreRecord(30, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 0, 100),
				20: makeFillPackageScoreRecord(20, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, -1, 0, 100),
				10: makeFillPackageScoreRecord(10, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 1700000001, 100),
			},
		}
		s.rcClient = fc

		sc := &pb.Scheme{
			Name:        fillPackageScoreScheme,
			Active:      true,
			Order:       pb.Scheme_GIVEN_ORDER,
			CurrentPick: 999,
			InstanceIds: []int64{40, 30, 10, 20},
			OrderingV2: map[int64]float64{
				40: 1700000002,
				30: 0,
				20: 0,
				10: 1700000001,
			},
		}

		if err := s.repickFillPackageScore(context.Background(), sc, &fillPackageScore{}); err != nil {
			t.Fatalf("repickFillPackageScore error: %v", err)
		}
		if sc.GetCurrentPick() != 20 {
			t.Fatalf("CurrentPick = %d, want 20 (never-listened tie-break lowest instance_id)", sc.GetCurrentPick())
		}
		if !slices.Equal(sc.GetInstanceIds(), []int64{20, 30, 10, 40}) {
			t.Errorf("sorted InstanceIds = %v, want [20 30 10 40]", sc.GetInstanceIds())
		}
		if len(fc.updateReqs) != 1 {
			t.Fatalf("expected 1 UpdateRecord call, got %d", len(fc.updateReqs))
		}
		req := fc.updateReqs[0]
		if req.GetUpdate().GetRelease().GetInstanceId() != 20 {
			t.Errorf("UpdateRecord InstanceId = %d, want 20", req.GetUpdate().GetRelease().GetInstanceId())
		}
		if req.GetUpdate().GetMetadata().GetCategory() != rcpb.ReleaseMetadata_PRE_VALIDATE {
			t.Errorf("UpdateRecord Category = %v, want PRE_VALIDATE", req.GetUpdate().GetMetadata().GetCategory())
		}
		if req.GetUpdate().GetMetadata().GetNewBoxState() != rcpb.ReleaseMetadata_BOX_UNKNOWN {
			t.Errorf("UpdateRecord NewBoxState = %v, want BOX_UNKNOWN (unbox=false)", req.GetUpdate().GetMetadata().GetNewBoxState())
		}
		if !req.GetUpdate().GetMetadata().GetDirty() {
			t.Errorf("expected UpdateRecord Dirty = true")
		}
		if !strings.Contains(req.GetReason(), fillPackageScoreScheme) {
			t.Errorf("UpdateRecord Reason = %q, want to contain %q", req.GetReason(), fillPackageScoreScheme)
		}
	})

	t.Run("preserves 1-second timestamp differences above float32 precision and falls back to legacy Ordering", func(t *testing.T) {
		s := InitTest()
		fc := &scriptedRecordClient{
			records: map[int64]*rcpb.Record{
				101: makeFillPackageScoreRecord(101, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 1700000002, 100),
				102: makeFillPackageScoreRecord(102, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 1700000001, 100),
				103: makeFillPackageScoreRecord(103, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 1600000000, 100),
			},
		}
		s.rcClient = fc

		sc := &pb.Scheme{
			Name:        fillPackageScoreScheme,
			Active:      true,
			InstanceIds: []int64{101, 102},
			OrderingV2: map[int64]float64{
				101: 1700000002,
				102: 1700000001,
			},
		}
		if err := s.repickFillPackageScore(context.Background(), sc, &fillPackageScore{}); err != nil {
			t.Fatalf("repickFillPackageScore error: %v", err)
		}
		if sc.GetCurrentPick() != 102 {
			t.Fatalf("CurrentPick = %d, want 102 (1700000001 < 1700000002)", sc.GetCurrentPick())
		}

		// Legacy Ordering fallback when OrderingV2 is nil/absent
		fc.updateReqs = nil
		scLegacy := &pb.Scheme{
			Name:        fillPackageScoreScheme,
			Active:      true,
			InstanceIds: []int64{101, 103},
			Ordering: map[int64]float32{
				101: 1700000000,
				103: 1600000000,
			},
		}
		if err := s.repickFillPackageScore(context.Background(), scLegacy, &fillPackageScore{}); err != nil {
			t.Fatalf("repickFillPackageScore legacy fallback error: %v", err)
		}
		if scLegacy.GetCurrentPick() != 103 {
			t.Fatalf("legacy fallback CurrentPick = %d, want 103", scLegacy.GetCurrentPick())
		}
	})

	t.Run("skips unarrived without removing and cleans deleted, ineligible, and externally completed records", func(t *testing.T) {
		s := InitTest()
		fc := &scriptedRecordClient{
			records: map[int64]*rcpb.Record{
				// 1: unarrived (DateArrived == 0) -> skip without removing
				1: makeFillPackageScoreRecord(1, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 10, 0),
				// 2: OutOfRange (omitted from fc.records) -> remove from InstanceIds & OrderingV2, NOT CompletedIds
				// 3: newly ineligible (wrong folder) -> remove from InstanceIds & OrderingV2, NOT CompletedIds
				3: makeFillPackageScoreRecord(3, 267116, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 30, 100),
				// 4: externally completed (package_score > 0 && IN_COLLECTION) -> move to CompletedIds + CompleteDate
				4: makeFillPackageScoreRecord(4, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 5, 40, 100),
				// 5: pickable candidate
				5: makeFillPackageScoreRecord(5, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 50, 100),
			},
		}
		s.rcClient = fc

		sc := &pb.Scheme{
			Name:        fillPackageScoreScheme,
			Active:      true,
			InstanceIds: []int64{1, 2, 3, 4, 5},
			OrderingV2: map[int64]float64{
				1: 10,
				2: 20,
				3: 30,
				4: 40,
				5: 50,
			},
			CompleteDate: make(map[int64]int64),
		}

		if err := s.repickFillPackageScore(context.Background(), sc, &fillPackageScore{}); err != nil {
			t.Fatalf("repickFillPackageScore error: %v", err)
		}
		if sc.GetCurrentPick() != 5 {
			t.Fatalf("CurrentPick = %d, want 5", sc.GetCurrentPick())
		}
		if !slices.Equal(sc.GetInstanceIds(), []int64{1, 5}) {
			t.Errorf("InstanceIds = %v, want [1 5]", sc.GetInstanceIds())
		}
		if !slices.Equal(sc.GetCompletedIds(), []int64{4}) {
			t.Errorf("CompletedIds = %v, want [4]", sc.GetCompletedIds())
		}
		if _, ok := sc.GetOrderingV2()[1]; !ok {
			t.Errorf("expected unarrived record 1 to remain in OrderingV2")
		}
		for _, removed := range []int64{2, 3, 4} {
			if _, ok := sc.GetOrderingV2()[removed]; ok {
				t.Errorf("expected record %d to be deleted from OrderingV2", removed)
			}
		}
		if sc.GetCompleteDate()[4] == 0 {
			t.Errorf("expected CompleteDate[4] > 0")
		}
		if _, ok := sc.GetCompleteDate()[2]; ok {
			t.Errorf("deleted record 2 should not have CompleteDate")
		}
		if _, ok := sc.GetCompleteDate()[3]; ok {
			t.Errorf("ineligible record 3 should not have CompleteDate")
		}
	})

	t.Run("transient GetRecord error aborts immediately without skipping ahead", func(t *testing.T) {
		s := InitTest()
		fc := &scriptedRecordClient{
			records: map[int64]*rcpb.Record{
				20: makeFillPackageScoreRecord(20, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 200, 100),
			},
			getErrs: map[int64]error{
				10: status.Error(codes.Unavailable, "transient get error"),
			},
		}
		s.rcClient = fc

		sc := &pb.Scheme{
			Name:        fillPackageScoreScheme,
			Active:      true,
			CurrentPick: 99,
			InstanceIds: []int64{20, 10},
			OrderingV2:  map[int64]float64{10: 100, 20: 200},
		}

		err := s.repickFillPackageScore(context.Background(), sc, &fillPackageScore{})
		if err == nil {
			t.Fatalf("expected error on transient GetRecord failure")
		}
		if sc.GetCurrentPick() != 0 {
			t.Errorf("CurrentPick = %d, want 0", sc.GetCurrentPick())
		}
		if !slices.Contains(sc.GetInstanceIds(), 10) {
			t.Errorf("failed candidate 10 was removed from InstanceIds: %v", sc.GetInstanceIds())
		}
		if len(fc.getReqs) != 1 || fc.getReqs[0].GetInstanceId() != 10 {
			t.Errorf("expected only GetRecord(10), got %+v", fc.getReqs)
		}
		if len(fc.updateReqs) != 0 {
			t.Errorf("expected no UpdateRecord calls, got %d", len(fc.updateReqs))
		}
	})

	t.Run("transient UpdateRecord error aborts immediately without skipping ahead", func(t *testing.T) {
		s := InitTest()
		fc := &scriptedRecordClient{
			records: map[int64]*rcpb.Record{
				10: makeFillPackageScoreRecord(10, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 100, 100),
				20: makeFillPackageScoreRecord(20, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 200, 100),
			},
			updateErrs: map[int64]error{
				10: status.Error(codes.Unavailable, "transient update error"),
			},
		}
		s.rcClient = fc

		sc := &pb.Scheme{
			Name:        fillPackageScoreScheme,
			Active:      true,
			CurrentPick: 99,
			InstanceIds: []int64{20, 10},
			OrderingV2:  map[int64]float64{10: 100, 20: 200},
		}

		err := s.repickFillPackageScore(context.Background(), sc, &fillPackageScore{})
		if err == nil {
			t.Fatalf("expected error on transient UpdateRecord failure")
		}
		if sc.GetCurrentPick() != 0 {
			t.Errorf("CurrentPick = %d, want 0", sc.GetCurrentPick())
		}
		if !slices.Contains(sc.GetInstanceIds(), 10) {
			t.Errorf("failed candidate 10 was removed from InstanceIds: %v", sc.GetInstanceIds())
		}
		if len(fc.getReqs) != 1 || len(fc.updateReqs) != 1 {
			t.Errorf("expected 1 GetRecord and 1 UpdateRecord call, got %d / %d", len(fc.getReqs), len(fc.updateReqs))
		}
	})

	t.Run("inactive, empty, or all unpickable leaves CurrentPick 0", func(t *testing.T) {
		s := InitTest()
		fc := &scriptedRecordClient{
			records: map[int64]*rcpb.Record{
				1: makeFillPackageScoreRecord(1, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 10, 0),
			},
		}
		s.rcClient = fc

		inactive := &pb.Scheme{Name: fillPackageScoreScheme, Active: false, CurrentPick: 5, InstanceIds: []int64{1}}
		if err := s.repickFillPackageScore(context.Background(), inactive, &fillPackageScore{}); err != nil || inactive.GetCurrentPick() != 0 {
			t.Fatalf("inactive repick got (%d, %v), want (0, nil)", inactive.GetCurrentPick(), err)
		}

		empty := &pb.Scheme{Name: fillPackageScoreScheme, Active: true, CurrentPick: 5}
		if err := s.repickFillPackageScore(context.Background(), empty, &fillPackageScore{}); err != nil || empty.GetCurrentPick() != 0 {
			t.Fatalf("empty repick got (%d, %v), want (0, nil)", empty.GetCurrentPick(), err)
		}
		if len(fc.getReqs) != 0 {
			t.Fatalf("expected no GetRecord calls for inactive/empty schemes, got %d", len(fc.getReqs))
		}

		unarrived := &pb.Scheme{Name: fillPackageScoreScheme, Active: true, CurrentPick: 5, InstanceIds: []int64{1}, OrderingV2: map[int64]float64{1: 10}}
		if err := s.repickFillPackageScore(context.Background(), unarrived, &fillPackageScore{}); err != nil || unarrived.GetCurrentPick() != 0 {
			t.Fatalf("all-unpickable repick got (%d, %v), want (0, nil)", unarrived.GetCurrentPick(), err)
		}
	})

	t.Run("s.repick dispatches fill_package_score without zero-ID CompletedIds pollution", func(t *testing.T) {
		s := InitTest()
		fc := &scriptedRecordClient{
			records: map[int64]*rcpb.Record{
				10: makeFillPackageScoreRecord(10, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 200, 100),
				20: makeFillPackageScoreRecord(20, twelveInchFolderID, rcpb.ReleaseMetadata_FILE_12_INCH, rcpb.ReleaseMetadata_IN_COLLECTION, 0, 100, 100),
			},
		}
		s.rcClient = fc

		sc := &pb.Scheme{
			Name:        fillPackageScoreScheme,
			Active:      true,
			Order:       pb.Scheme_GIVEN_ORDER,
			InstanceIds: []int64{10, 20},
			OrderingV2:  map[int64]float64{10: 200, 20: 100},
		}

		s.repick(context.Background(), sc)

		if sc.GetCurrentPick() != 20 {
			t.Fatalf("CurrentPick = %d, want 20", sc.GetCurrentPick())
		}
		if len(sc.GetCompletedIds()) != 0 {
			t.Errorf("CompletedIds = %v, want empty (no 0 pollution)", sc.GetCompletedIds())
		}
	})
}
