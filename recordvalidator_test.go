package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"google.golang.org/grpc"

	gdpb "github.com/brotherlogic/godiscogs/proto"
	rcpb "github.com/brotherlogic/recordcollection/proto"
	pb "github.com/brotherlogic/recordvalidator/proto"
)

type fakeRecordClient struct {
	queryReqs  []*rcpb.QueryRecordsRequest
	getReqs    []*rcpb.GetRecordRequest
	updateReqs []*rcpb.UpdateRecordRequest

	queryResp  *rcpb.QueryRecordsResponse
	queryErr   error
	getResp    map[int64]*rcpb.Record
	getErr     error
	updateResp *rcpb.UpdateRecordsResponse
	updateErr  error
}

func (f *fakeRecordClient) QueryRecords(ctx context.Context, in *rcpb.QueryRecordsRequest, opts ...grpc.CallOption) (*rcpb.QueryRecordsResponse, error) {
	f.queryReqs = append(f.queryReqs, in)
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	if f.queryResp != nil {
		return f.queryResp, nil
	}
	return &rcpb.QueryRecordsResponse{}, nil
}

func (f *fakeRecordClient) GetRecord(ctx context.Context, in *rcpb.GetRecordRequest, opts ...grpc.CallOption) (*rcpb.GetRecordResponse, error) {
	f.getReqs = append(f.getReqs, in)
	if f.getErr != nil {
		return nil, f.getErr
	}
	rec := f.getResp[in.GetInstanceId()]
	return &rcpb.GetRecordResponse{Record: rec}, nil
}

func (f *fakeRecordClient) UpdateRecord(ctx context.Context, in *rcpb.UpdateRecordRequest, opts ...grpc.CallOption) (*rcpb.UpdateRecordsResponse, error) {
	f.updateReqs = append(f.updateReqs, in)
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	if f.updateResp != nil {
		return f.updateResp, nil
	}
	return &rcpb.UpdateRecordsResponse{}, nil
}

func TestGetFolderRecords(t *testing.T) {
	t.Run("queries requested folder via injected client", func(t *testing.T) {
		s := InitTest()
		fc := &fakeRecordClient{
			queryResp: &rcpb.QueryRecordsResponse{InstanceIds: []int64{101, 202, 303}},
		}
		s.rcClient = fc

		got, err := s.getFolderRecords(context.Background(), twelveInchFolderID)
		if err != nil {
			t.Fatalf("getFolderRecords returned unexpected error: %v", err)
		}
		if len(fc.queryReqs) != 1 {
			t.Fatalf("expected 1 QueryRecords call, got %d", len(fc.queryReqs))
		}
		if gotFolder := fc.queryReqs[0].GetFolderId(); gotFolder != twelveInchFolderID {
			t.Fatalf("QueryRecords FolderId = %d, want %d", gotFolder, twelveInchFolderID)
		}
		if len(got) != 3 || got[0] != 101 || got[1] != 202 || got[2] != 303 {
			t.Fatalf("getFolderRecords() = %v, want [101 202 303]", got)
		}
	})

	t.Run("propagates RPC error", func(t *testing.T) {
		s := InitTest()
		fc := &fakeRecordClient{
			queryErr: errors.New("rpc failure"),
		}
		s.rcClient = fc

		_, err := s.getFolderRecords(context.Background(), twelveInchFolderID)
		if err == nil {
			t.Fatalf("expected error from getFolderRecords, got nil")
		}
	})

	t.Run("respects failLoadAll without dialing client", func(t *testing.T) {
		s := InitTest()
		fc := &fakeRecordClient{
			queryResp: &rcpb.QueryRecordsResponse{InstanceIds: []int64{101}},
		}
		s.rcClient = fc
		s.failLoadAll = true

		_, err := s.getFolderRecords(context.Background(), twelveInchFolderID)
		if err == nil {
			t.Fatalf("expected error when failLoadAll is true, got nil")
		}
		if len(fc.queryReqs) != 0 {
			t.Fatalf("expected no QueryRecords calls when failLoadAll is true, got %d", len(fc.queryReqs))
		}
	})

	t.Run("preserves test mock when rcClient is nil", func(t *testing.T) {
		s := InitTest()
		s.rcClient = nil

		got, err := s.getFolderRecords(context.Background(), twelveInchFolderID)
		if err != nil {
			t.Fatalf("getFolderRecords returned unexpected error: %v", err)
		}
		if len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 {
			t.Fatalf("getFolderRecords() = %v, want [1 2 3]", got)
		}
	})
}

func TestRecordClientSeamMethods(t *testing.T) {
	t.Run("loadRecord uses injected rcClient and respects failRecordLoad", func(t *testing.T) {
		s := InitTest()
		want := &rcpb.Record{
			Release:  &gdpb.Release{InstanceId: 42, FolderId: twelveInchFolderID},
			Metadata: &rcpb.ReleaseMetadata{PackageScore: -1},
		}
		fc := &fakeRecordClient{
			getResp: map[int64]*rcpb.Record{42: want},
		}
		s.rcClient = fc

		got, err := s.loadRecord(context.Background(), 42)
		if err != nil {
			t.Fatalf("loadRecord returned unexpected error: %v", err)
		}
		if got != want {
			t.Fatalf("loadRecord() = %v, want %v", got, want)
		}
		if len(fc.getReqs) != 1 || fc.getReqs[0].GetInstanceId() != 42 {
			t.Fatalf("expected GetRecord(42), got %+v", fc.getReqs)
		}

		fc.getErr = errors.New("get failed")
		if _, err := s.loadRecord(context.Background(), 42); err == nil {
			t.Fatalf("expected RPC error propagation from loadRecord")
		}

		fc.getErr = nil
		s.failRecordLoad = true
		if _, err := s.loadRecord(context.Background(), 42); err == nil {
			t.Fatalf("expected error when failRecordLoad is true")
		}
		if len(fc.getReqs) != 2 {
			t.Fatalf("expected failRecordLoad to short-circuit before rcClient, got %d calls", len(fc.getReqs))
		}
	})

	t.Run("loadRecord preserves legacy s.test behavior when rcClient is nil", func(t *testing.T) {
		s := InitTest()
		r1, err := s.loadRecord(context.Background(), 1)
		if err != nil || r1.GetMetadata().GetGoalFolder() != 2259637 {
			t.Fatalf("loadRecord(1) = (%v, %v), want GoalFolder 2259637", r1, err)
		}
		r2, err := s.loadRecord(context.Background(), 2)
		if err != nil || r2.GetMetadata().GetRecordWidth() != 1.2 {
			t.Fatalf("loadRecord(2) = (%v, %v), want RecordWidth 1.2", r2, err)
		}
	})

	t.Run("getRecord uses injected rcClient and respects failLoadAll", func(t *testing.T) {
		s := InitTest()
		want := &rcpb.Record{
			Release: &gdpb.Release{InstanceId: 55},
		}
		fc := &fakeRecordClient{
			getResp: map[int64]*rcpb.Record{55: want},
		}
		s.rcClient = fc

		got, err := s.getRecord(context.Background(), 55)
		if err != nil {
			t.Fatalf("getRecord returned unexpected error: %v", err)
		}
		if got != want {
			t.Fatalf("getRecord() = %v, want %v", got, want)
		}
		if len(fc.getReqs) != 1 || fc.getReqs[0].GetInstanceId() != 55 {
			t.Fatalf("expected GetRecord(55), got %+v", fc.getReqs)
		}

		fc.getErr = errors.New("getRecord rpc failure")
		if _, err := s.getRecord(context.Background(), 55); err == nil {
			t.Fatalf("expected RPC error propagation from getRecord")
		}

		fc.getErr = nil
		s.failLoadAll = true
		if _, err := s.getRecord(context.Background(), 55); err == nil {
			t.Fatalf("expected error when failLoadAll is true")
		}
		if len(fc.getReqs) != 2 {
			t.Fatalf("expected failLoadAll to short-circuit before rcClient, got %d calls", len(fc.getReqs))
		}
	})

	t.Run("update uses injected rcClient with expected fields", func(t *testing.T) {
		s := InitTest()
		fc := &fakeRecordClient{}
		s.rcClient = fc

		if err := s.update(context.Background(), 77, false, false, fillPackageScoreScheme); err != nil {
			t.Fatalf("update returned unexpected error: %v", err)
		}
		if len(fc.updateReqs) != 1 {
			t.Fatalf("expected 1 UpdateRecord call, got %d", len(fc.updateReqs))
		}
		req := fc.updateReqs[0]
		if !strings.Contains(req.GetReason(), fillPackageScoreScheme) {
			t.Fatalf("Reason = %q, want to contain %q", req.GetReason(), fillPackageScoreScheme)
		}
		if req.GetUpdate().GetRelease().GetInstanceId() != 77 {
			t.Fatalf("InstanceId = %d, want 77", req.GetUpdate().GetRelease().GetInstanceId())
		}
		if req.GetUpdate().GetMetadata().GetCategory() != rcpb.ReleaseMetadata_PRE_VALIDATE {
			t.Fatalf("Category = %v, want PRE_VALIDATE", req.GetUpdate().GetMetadata().GetCategory())
		}
		if !req.GetUpdate().GetMetadata().GetDirty() {
			t.Fatalf("expected Dirty = true")
		}
		if req.GetUpdate().GetMetadata().GetNewBoxState() != rcpb.ReleaseMetadata_BOX_UNKNOWN {
			t.Fatalf("NewBoxState = %v, want BOX_UNKNOWN", req.GetUpdate().GetMetadata().GetNewBoxState())
		}

		if err := s.update(context.Background(), 78, true, true, "other"); err != nil {
			t.Fatalf("update(soft=true, unbox=true) returned unexpected error: %v", err)
		}
		req2 := fc.updateReqs[1]
		if req2.GetUpdate().GetMetadata().GetCategory() != rcpb.ReleaseMetadata_PRE_SOFT_VALIDATE {
			t.Fatalf("Category = %v, want PRE_SOFT_VALIDATE", req2.GetUpdate().GetMetadata().GetCategory())
		}
		if req2.GetUpdate().GetMetadata().GetNewBoxState() != rcpb.ReleaseMetadata_OUT_OF_BOX {
			t.Fatalf("NewBoxState = %v, want OUT_OF_BOX", req2.GetUpdate().GetMetadata().GetNewBoxState())
		}

		fc.updateErr = errors.New("update failed")
		if err := s.update(context.Background(), 79, false, false, fillPackageScoreScheme); err == nil {
			t.Fatalf("expected RPC error propagation from update")
		}
	})

	t.Run("update preserves legacy s.test behavior when rcClient is nil", func(t *testing.T) {
		s := InitTest()
		if err := s.update(context.Background(), 1, false, false, fillPackageScoreScheme); err != nil {
			t.Fatalf("update with s.test=true and rcClient=nil failed: %v", err)
		}
	})
}

func TestLoadFillPackageScoreConfigAndOrderingV2(t *testing.T) {
	ctx := context.Background()
	s := InitTest()

	seed := &pb.Schemes{
		Schemes: []*pb.Scheme{
			{
				Name:           fillPackageScoreScheme,
				Active:         false,
				Order:          pb.Scheme_RANDOM,
				Unbox:          true,
				Soft:           true,
				LastValidation: time.Now().Unix(),
				InstanceIds:    []int64{10, 20},
				OrderingV2: map[int64]float64{
					10: 0,
					20: 1700000001,
					99: 1700000005,
				},
			},
			{Name: "keepers", LastValidation: time.Now().Unix()},
			{Name: "very_old_twelves", LastValidation: time.Now().Unix()},
			{Name: "keepers_single", LastValidation: time.Now().Unix()},
			{Name: "keepers_12_single", LastValidation: time.Now().Unix()},
			{Name: "old_age", Active: true, LastValidation: time.Now().Unix()},
		},
	}
	if err := s.GoServer.KSclient.Save(ctx, SCHEMES, seed); err != nil {
		t.Fatalf("failed to seed keystore: %v", err)
	}

	loaded, err := s.load(ctx)
	if err != nil {
		t.Fatalf("load() returned unexpected error: %v", err)
	}

	byName := make(map[string]*pb.Scheme)
	for _, sc := range loaded.GetSchemes() {
		byName[sc.GetName()] = sc
	}

	fps := byName[fillPackageScoreScheme]
	if fps == nil {
		t.Fatalf("missing %s scheme after load", fillPackageScoreScheme)
	}
	if !fps.GetActive() {
		t.Errorf("%s Active = false, want true", fillPackageScoreScheme)
	}
	if fps.GetOrder() != pb.Scheme_GIVEN_ORDER {
		t.Errorf("%s Order = %v, want GIVEN_ORDER", fillPackageScoreScheme, fps.GetOrder())
	}
	if fps.GetUnbox() {
		t.Errorf("%s Unbox = true, want false", fillPackageScoreScheme)
	}
	if fps.GetSoft() {
		t.Errorf("%s Soft = true, want false", fillPackageScoreScheme)
	}
	if len(fps.GetOrderingV2()) != 2 {
		t.Errorf("OrderingV2 len = %d, want 2 (%v)", len(fps.GetOrderingV2()), fps.GetOrderingV2())
	}
	if v, ok := fps.GetOrderingV2()[10]; !ok || v != 0 {
		t.Errorf("OrderingV2[10] = (%v, %v), want (0, true)", v, ok)
	}
	if v, ok := fps.GetOrderingV2()[20]; !ok || v != 1700000001 {
		t.Errorf("OrderingV2[20] = (%v, %v), want (1700000001, true)", v, ok)
	}
	if _, ok := fps.GetOrderingV2()[99]; ok {
		t.Errorf("expected stale key 99 to be pruned from OrderingV2")
	}

	for _, activeName := range []string{"keepers", "very_old_twelves", "keepers_single", "keepers_12_single"} {
		if sc := byName[activeName]; sc == nil || !sc.GetActive() {
			t.Errorf("expected legacy scheme %s to remain active", activeName)
		}
	}
	if sc := byName["old_age"]; sc == nil || sc.GetActive() {
		t.Errorf("expected inactive legacy scheme old_age to remain inactive")
	}

	// Verify load initializes nil OrderingV2 for fill_package_score.
	if err := s.GoServer.KSclient.Save(ctx, SCHEMES, &pb.Schemes{
		Schemes: []*pb.Scheme{
			{
				Name:           fillPackageScoreScheme,
				LastValidation: time.Now().Unix(),
			},
		},
	}); err != nil {
		t.Fatalf("failed to seed nil OrderingV2 scheme: %v", err)
	}
	loadedNil, err := s.load(ctx)
	if err != nil {
		t.Fatalf("load() with nil OrderingV2 failed: %v", err)
	}
	if loadedNil.GetSchemes()[0].OrderingV2 == nil {
		t.Fatalf("expected OrderingV2 to be initialized when nil for %s", fillPackageScoreScheme)
	}
}

func TestValidateSchemePrunesOrderingV2WithEmptyCompletedIds(t *testing.T) {
	s := InitTest()
	sc := &pb.Scheme{
		Name:           fillPackageScoreScheme,
		LastValidation: 0,
		InstanceIds:    []int64{10, 20},
		CompletedIds:   nil,
		OrderingV2: map[int64]float64{
			10: 0,
			20: 1700000001,
			99: 1700000005,
		},
	}

	s.validateScheme(sc)

	if len(sc.OrderingV2) != 2 {
		t.Fatalf("OrderingV2 len = %d, want 2 (%v)", len(sc.OrderingV2), sc.OrderingV2)
	}
	if v, ok := sc.OrderingV2[10]; !ok || v != 0 {
		t.Errorf("OrderingV2[10] = (%v, %v), want (0, true)", v, ok)
	}
	if v, ok := sc.OrderingV2[20]; !ok || v != 1700000001 {
		t.Errorf("OrderingV2[20] = (%v, %v), want (1700000001, true)", v, ok)
	}
	if _, ok := sc.OrderingV2[99]; ok {
		t.Errorf("expected stale key 99 to be pruned from OrderingV2 when CompletedIds is empty")
	}
}

func gaugeValue(t *testing.T, g prometheus.Gauge) float64 {
	t.Helper()
	var m dto.Metric
	if err := g.Write(&m); err != nil {
		t.Fatalf("failed to read gauge metric: %v", err)
	}
	return m.GetGauge().GetValue()
}

func TestUpdateMetricsFillPackageScoreGuards(t *testing.T) {
	assertFinite := func(t *testing.T, name string, g prometheus.Gauge) float64 {
		t.Helper()
		v := gaugeValue(t, g)
		if math.IsNaN(v) || math.IsInf(v, 0) {
			t.Fatalf("gauge %s produced non-finite value %v", name, v)
		}
		return v
	}

	checkAllFinite := func(t *testing.T, active bool) {
		t.Helper()
		assertFinite(t, "doneCount", doneCount.With(prometheus.Labels{"scheme": fillPackageScoreScheme}))
		assertFinite(t, "toGo", toGo.With(prometheus.Labels{"scheme": fillPackageScoreScheme, "active": fmt.Sprintf("%v", active)}))
		assertFinite(t, "completion", completion.With(prometheus.Labels{"scheme": fillPackageScoreScheme}))
		assertFinite(t, "completionDate", completionDate.With(prometheus.Labels{"scheme": fillPackageScoreScheme}))
		assertFinite(t, "perDay", perDay.With(prometheus.Labels{"scheme": fillPackageScoreScheme}))
		assertFinite(t, "completionDateV2", completionDateV2.With(prometheus.Labels{"scheme": fillPackageScoreScheme}))
		assertFinite(t, "toDay", toDay.With(prometheus.Labels{"scheme": fillPackageScoreScheme}))
	}

	t.Run("empty instance and completed ids (total=0, prop=0, compPerDay=0)", func(t *testing.T) {
		s := InitTest()
		sc := &pb.Scheme{
			Name:      fillPackageScoreScheme,
			Active:    true,
			StartTime: time.Now().Add(-time.Hour).Unix(),
		}
		s.updateMetrics(&pb.Schemes{Schemes: []*pb.Scheme{sc}})
		checkAllFinite(t, true)

		if got := gaugeValue(t, completion.With(prometheus.Labels{"scheme": fillPackageScoreScheme})); got != 0 {
			t.Errorf("completion = %v, want 0", got)
		}
		if got := gaugeValue(t, completionDate.With(prometheus.Labels{"scheme": fillPackageScoreScheme})); got != 0 {
			t.Errorf("completionDate = %v, want 0", got)
		}
		if got := gaugeValue(t, completionDateV2.With(prometheus.Labels{"scheme": fillPackageScoreScheme})); got != 0 {
			t.Errorf("completionDateV2 = %v, want 0", got)
		}
	})

	t.Run("non-empty instances and empty completed ids (prop=0, compPerDay=0)", func(t *testing.T) {
		s := InitTest()
		sc := &pb.Scheme{
			Name:        fillPackageScoreScheme,
			Active:      true,
			StartTime:   time.Now().Add(-24 * time.Hour).Unix(),
			InstanceIds: []int64{1, 2, 3},
		}
		s.updateMetrics(&pb.Schemes{Schemes: []*pb.Scheme{sc}})
		checkAllFinite(t, true)

		if got := gaugeValue(t, completion.With(prometheus.Labels{"scheme": fillPackageScoreScheme})); got != 0 {
			t.Errorf("completion = %v, want 0", got)
		}
		if got := gaugeValue(t, completionDate.With(prometheus.Labels{"scheme": fillPackageScoreScheme})); got != 0 {
			t.Errorf("completionDate = %v, want 0", got)
		}
		if got := gaugeValue(t, completionDateV2.With(prometheus.Labels{"scheme": fillPackageScoreScheme})); got != 0 {
			t.Errorf("completionDateV2 = %v, want 0", got)
		}
	})

	t.Run("no completions in last 14 days (compPerDay=0)", func(t *testing.T) {
		s := InitTest()
		old := time.Now().Add(-30 * 24 * time.Hour).Unix()
		sc := &pb.Scheme{
			Name:         fillPackageScoreScheme,
			Active:       true,
			StartTime:    time.Now().Add(-40 * 24 * time.Hour).Unix(),
			InstanceIds:  []int64{1, 2},
			CompletedIds: []int64{3, 4},
			CompleteDate: map[int64]int64{3: old, 4: old},
		}
		s.updateMetrics(&pb.Schemes{Schemes: []*pb.Scheme{sc}})
		checkAllFinite(t, true)

		if got := gaugeValue(t, perDay.With(prometheus.Labels{"scheme": fillPackageScoreScheme})); got != 0 {
			t.Errorf("perDay = %v, want 0", got)
		}
		if got := gaugeValue(t, completionDateV2.With(prometheus.Labels{"scheme": fillPackageScoreScheme})); got != 0 {
			t.Errorf("completionDateV2 = %v, want 0", got)
		}
	})

	t.Run("normal case with recent completions", func(t *testing.T) {
		s := InitTest()
		recent := time.Now().Add(-2 * time.Hour).Unix()
		sc := &pb.Scheme{
			Name:         fillPackageScoreScheme,
			Active:       true,
			StartTime:    time.Now().Add(-24 * time.Hour).Unix(),
			InstanceIds:  []int64{1, 2},
			CompletedIds: []int64{3, 4},
			CompleteDate: map[int64]int64{3: recent, 4: recent},
		}
		s.updateMetrics(&pb.Schemes{Schemes: []*pb.Scheme{sc}})
		checkAllFinite(t, true)

		if got := gaugeValue(t, doneCount.With(prometheus.Labels{"scheme": fillPackageScoreScheme})); got != 2 {
			t.Errorf("doneCount = %v, want 2", got)
		}
		if got := gaugeValue(t, toGo.With(prometheus.Labels{"scheme": fillPackageScoreScheme, "active": "true"})); got != 2 {
			t.Errorf("toGo = %v, want 2", got)
		}
		if got := gaugeValue(t, completion.With(prometheus.Labels{"scheme": fillPackageScoreScheme})); got != 0.5 {
			t.Errorf("completion = %v, want 0.5", got)
		}
	})
}
