package main

import (
	"cmp"
	"fmt"
	"math/rand"
	"slices"
	"sort"
	"time"

	pb "github.com/brotherlogic/recordvalidator/proto"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"golang.org/x/net/context"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func removeID(ids []int64, target int64) ([]int64, bool) {
	origLen := len(ids)
	out := slices.DeleteFunc(ids, func(id int64) bool {
		return id == target
	})
	return out, len(out) != origLen
}

func addUniqueID(ids []int64, target int64) ([]int64, bool) {
	if slices.Contains(ids, target) {
		return ids, false
	}
	return append(ids, target), true
}

func orderValue(sc *pb.Scheme, iid int64) float64 {
	if v, ok := sc.GetOrderingV2()[iid]; ok {
		return v
	}
	return float64(sc.GetOrdering()[iid])
}

var (
	resets = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "recordvalidator_reset",
		Help: "The size of the print queue",
	}, []string{"scheme"})
)

func (s *Server) validateScheme(sc *pb.Scheme) {
	if time.Since(time.Unix(sc.GetLastValidation(), 0)) < time.Hour*24 {
		return
	}
	sc.LastValidation = time.Now().Unix()

	//Ensure we don't have something in togo and complete at the same time
	var nc []int64
	for _, c := range sc.GetCompletedIds() {
		found := false
		for _, c2 := range sc.GetInstanceIds() {
			if c2 == c {
				found = true
			}
		}

		if !found {
			nc = append(nc, c)
		}
	}
	sc.CompletedIds = nc

	for k, _ := range sc.GetCompleteDate() {
		found := false
		for _, c := range sc.GetCompletedIds() {
			if c == k {
				found = true
			}
		}

		if !found {
			delete(sc.CompleteDate, k)
		}
	}

	for _, c := range sc.GetCompletedIds() {
		found := false
		for cd := range sc.GetCompleteDate() {
			if cd == c {
				found = true
			}
		}

		if !found {
			sc.CompleteDate[c] = time.Now().Unix()
			resets.With(prometheus.Labels{"scheme": sc.GetName()}).Inc()
		}

		for key, _ := range sc.GetOrdering() {
			found := false
			for _, k := range sc.GetInstanceIds() {
				if k == key {
					found = true
				}
			}

			if !found {
				delete(sc.Ordering, key)
			}
		}
	}

	if len(sc.GetOrderingV2()) > 0 {
		instanceSet := make(map[int64]struct{}, len(sc.GetInstanceIds()))
		for _, iid := range sc.GetInstanceIds() {
			instanceSet[iid] = struct{}{}
		}
		for key := range sc.OrderingV2 {
			if _, ok := instanceSet[key]; !ok {
				delete(sc.OrderingV2, key)
			}
		}
	}
}

func (s *Server) repick(ctx context.Context, sc *pb.Scheme) {
	s.CtxLog(ctx, fmt.Sprintf("Running repick with %v for %v", len(sc.InstanceIds), sc.GetName()))
	defer func() {
		s.CtxLog(ctx, fmt.Sprintf("Ran repick for %v -> %v", sc.GetName(), sc.GetCurrentPick()))
	}()

	if sc.GetName() == fillPackageScoreScheme {
		var sg schemeGenerator
		for _, sch := range s.sgs {
			if sch.name() == fillPackageScoreScheme {
				sg = sch
				break
			}
		}
		if sg == nil {
			sg = &fillPackageScore{}
		}
		if err := s.repickFillPackageScore(ctx, sc, sg); err != nil {
			s.CtxLog(ctx, fmt.Sprintf("repickFillPackageScore failed: %v", err))
		}
		return
	}

	// Don't repick if there's nothing to pick
	if len(sc.InstanceIds) == 0 {
		return
	}

	// Don't repick if the scheme is not active
	if !sc.GetActive() {
		return
	}

	sc.CurrentPick = 0
	ntg := []int64{}

	for _, tg := range sc.GetInstanceIds() {
		if tg != sc.GetCurrentPick() {
			ntg = append(ntg, tg)
		}
	}
	sc.InstanceIds = ntg
	sc.CompletedIds = append(sc.CompletedIds, sc.GetCurrentPick())
	sc.CompleteDate[sc.GetCurrentPick()] = time.Now().Unix()

	// Shuffle the instance ids
	switch sc.Order {
	case pb.Scheme_RANDOM:
		rand.Seed(time.Now().UnixNano())
		rand.Shuffle(len(sc.InstanceIds), func(i, j int) { sc.InstanceIds[i], sc.InstanceIds[j] = sc.InstanceIds[j], sc.InstanceIds[i] })
	case pb.Scheme_ORDER:
		sort.SliceStable(sc.InstanceIds, func(i, j int) bool {
			return sc.InstanceIds[i] < sc.InstanceIds[j]
		})
	case pb.Scheme_REVERSE_ORDER:
		sort.SliceStable(sc.InstanceIds, func(i, j int) bool {
			return sc.InstanceIds[i] > sc.InstanceIds[j]
		})
	case pb.Scheme_GIVEN_ORDER:
		sort.SliceStable(sc.InstanceIds, func(i, j int) bool {
			return sc.Ordering[sc.InstanceIds[i]] < sc.Ordering[sc.InstanceIds[j]]
		})
	}

	var scheme schemeGenerator
	for _, sch := range s.sgs {
		if sch.name() == sc.GetName() {
			scheme = sch
		}
	}

	if scheme != nil {
		// Find the first instance that is still relevant
		for _, iid := range sc.InstanceIds {
			rec, err := s.getRecord(ctx, iid)
			if err != nil {
				s.CtxLog(ctx, fmt.Sprintf("Repick load failed: %v", err))
			}

			if rec.GetMetadata().GetDateArrived() == 0 {
				s.CtxLog(ctx, fmt.Sprintf("Skipping %v because of date arrived", iid))
				continue
			}

			stillMatch, invalid, _ := scheme.filter(rec)

			s.CtxLog(ctx, fmt.Sprintf("%v is %v (%v) for %v", iid, invalid, stillMatch, scheme.name()))
			if invalid {
				in := []int64{}
				for _, tg := range sc.GetInstanceIds() {
					if tg != iid {
						in = append(in, tg)
					}
				}
				sc.InstanceIds = in
				sc.CompleteDate[iid] = time.Now().Unix()
				sc.CompletedIds = append(sc.CompletedIds, iid)
			} else if stillMatch {
				err := s.update(ctx, iid, sc.GetSoft(), sc.GetUnbox(), scheme.name())
				if err == nil {
					sc.CurrentPick = iid
					return
				}
			} else {
				//This record no longer applies
				in := []int64{}
				for _, tg := range sc.GetInstanceIds() {
					if tg != iid {
						in = append(in, tg)
					}
				}
				sc.InstanceIds = in
			}
		}
	}
}

func (s *Server) repickFillPackageScore(ctx context.Context, sc *pb.Scheme, sg schemeGenerator) error {
	if sg == nil {
		sg = &fillPackageScore{}
	}

	sc.CurrentPick = 0
	if !sc.GetActive() || len(sc.InstanceIds) == 0 {
		return nil
	}

	slices.SortFunc(sc.InstanceIds, func(a, b int64) int {
		if c := cmp.Compare(orderValue(sc, a), orderValue(sc, b)); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})

	candidates := slices.Clone(sc.InstanceIds)
	for _, iid := range candidates {
		rec, err := s.getRecord(ctx, iid)
		if err != nil {
			if status.Code(err) == codes.OutOfRange {
				sc.InstanceIds, _ = removeID(sc.InstanceIds, iid)
				delete(sc.OrderingV2, iid)
				continue
			}
			return err
		}

		if rec.GetMetadata().GetDateArrived() == 0 {
			continue
		}

		marked, done, order := sg.filter(rec)
		if sc.OrderingV2 == nil {
			sc.OrderingV2 = make(map[int64]float64)
		}
		sc.OrderingV2[iid] = order

		if !marked {
			sc.InstanceIds, _ = removeID(sc.InstanceIds, iid)
			delete(sc.OrderingV2, iid)
			continue
		}

		if done {
			sc.InstanceIds, _ = removeID(sc.InstanceIds, iid)
			delete(sc.OrderingV2, iid)
			sc.CompletedIds, _ = addUniqueID(sc.CompletedIds, iid)
			if sc.CompleteDate == nil {
				sc.CompleteDate = make(map[int64]int64)
			}
			sc.CompleteDate[iid] = time.Now().Unix()
			continue
		}

		if err := s.update(ctx, iid, false, false, fillPackageScoreScheme); err != nil {
			return err
		}
		sc.CurrentPick = iid
		return nil
	}

	return nil
}

func (s *Server) initFillPackageScore(ctx context.Context, sg schemeGenerator) (*pb.Scheme, error) {
	scheme := &pb.Scheme{
		Name:         fillPackageScoreScheme,
		StartTime:    time.Now().Unix(),
		Order:        pb.Scheme_GIVEN_ORDER,
		Active:       true,
		CompleteDate: make(map[int64]int64),
		OrderingV2:   make(map[int64]float64),
	}

	iids, err := s.getFolderRecords(ctx, twelveInchFolderID)
	if err != nil {
		return nil, err
	}

	for _, iid := range iids {
		r, err := s.loadRecord(ctx, iid)
		if err != nil {
			if status.Code(err) == codes.OutOfRange {
				continue
			}
			return nil, err
		}

		marked, done, order := sg.filter(r)
		if !marked {
			continue
		}
		if done {
			scheme.CompletedIds, _ = addUniqueID(scheme.CompletedIds, iid)
			scheme.CompleteDate[iid] = time.Now().Unix()
		} else {
			scheme.InstanceIds, _ = addUniqueID(scheme.InstanceIds, iid)
			scheme.OrderingV2[iid] = order
		}
	}

	return scheme, nil
}

func (s *Server) initScheme(ctx context.Context, sg schemeGenerator) (*pb.Scheme, error) {
	if sg.name() == fillPackageScoreScheme {
		return s.initFillPackageScore(ctx, sg)
	}
	var scheme *pb.Scheme
	s.CtxLog(ctx, fmt.Sprintf("Init shceme: %v", sg.name()))
	defer s.CtxLog(ctx, fmt.Sprintf("Init of %v complete -> %v", sg.name(), len(scheme.GetInstanceIds())))

	schemes, err := s.load(ctx)
	if err != nil {
		return nil, err
	}

	var scs []*pb.Scheme
	var seen []string
	for _, sc := range schemes.GetSchemes() {
		seens := false
		for _, se := range seen {
			if se == sc.GetName() {
				seens = true
			}
		}

		if sc.GetName() == sg.name() {
			scheme = sc
		}

		if !seens {
			scs = append(scs)
			seen = append(seen, sc.GetName())
		}
	}

	if scheme == nil {
		scheme = &pb.Scheme{Name: sg.name(), StartTime: time.Now().Unix(), Ordering: make(map[int64]float32)}
	}

	if sg.name() == "old_age" || sg.name() == "old_age_twelves" {
		scheme.Unbox = true
		scheme.Order = pb.Scheme_ORDER
	}

	if sg.name() == "new_age" || sg.name() == "new_age_twelves" {
		scheme.Unbox = true
		scheme.Order = pb.Scheme_REVERSE_ORDER
	}

	if sg.name() == "seven_inch_sleeves" {
		scheme.Soft = true
	}

	if sg.name() == "bad_ones" {
		scheme.Order = pb.Scheme_GIVEN_ORDER
	}

	if sg.name() == "bad_ones_twelves" {
		scheme.Unbox = true
		scheme.Order = pb.Scheme_GIVEN_ORDER
	}

	//Init everything empty
	iids, err := s.getAllRecords(ctx)
	if err != nil {
		return nil, err
	}
	for _, iid := range iids {
		r, err := s.loadRecord(ctx, iid)
		if err != nil {
			return nil, err
		}

		f, p, o := sg.filter(r)
		if scheme.Ordering == nil {
			scheme.Ordering = make(map[int64]float32)
		}
		scheme.Ordering[iid] = float32(o)
		s.CtxLog(ctx, fmt.Sprintf("Found %v -> %v,%v", r.GetRelease().GetInstanceId(), f, p))
		if f {
			scheme.InstanceIds = append(scheme.InstanceIds, iid)
			if p {
				scheme.CompletedIds = append(scheme.CompletedIds, iid)
			}
		}
	}
	return scheme, nil
}
