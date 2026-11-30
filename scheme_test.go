package main

import (
	"testing"

	gdpb "github.com/brotherlogic/godiscogs/proto"
	rcpb "github.com/brotherlogic/recordcollection/proto"
)

var _ schemeGenerator = (*fillPackageScore)(nil)

func TestKeeperScheme(t *testing.T) {
	k := &keeperScheme{}

	if k.name() != "keeper_width" {
		t.Errorf("Huh")
	}

	var order float64
	f, p, order := k.filter(&rcpb.Record{Metadata: &rcpb.ReleaseMetadata{GoalFolder: 2259637, RecordWidth: 4.5}})
	_ = order

	if !f || !p {
		t.Errorf("Problem filtering: %v and %v", f, p)
	}
}

func TestFillPackageScoreName(t *testing.T) {
	s := &fillPackageScore{}
	if got := s.name(); got != "fill_package_score" {
		t.Fatalf("fillPackageScore.name() = %q, want %q", got, "fill_package_score")
	}
}

func TestFillPackageScoreFilter(t *testing.T) {
	s := &fillPackageScore{}

	baseRecord := func(cat rcpb.ReleaseMetadata_Category, filedUnder rcpb.ReleaseMetadata_FileSize, folderID int32, goalFolder int32, boxState rcpb.ReleaseMetadata_BoxState, formatQty int32, pkgScore int32, lastListen int64) *rcpb.Record {
		return &rcpb.Record{
			Release: &gdpb.Release{
				FolderId:       folderID,
				FormatQuantity: formatQty,
			},
			Metadata: &rcpb.ReleaseMetadata{
				Category:       cat,
				FiledUnder:     filedUnder,
				GoalFolder:     goalFolder,
				BoxState:       boxState,
				PackageScore:   pkgScore,
				LastListenTime: lastListen,
			},
		}
	}

	type testCase struct {
		name       string
		rec        *rcpb.Record
		wantMarked bool
		wantDone   bool
		wantOrder  float64
	}

	var cases []testCase

	// Eligible combinations across Category, FormatQuantity, and BoxState.
	for _, cat := range []rcpb.ReleaseMetadata_Category{
		rcpb.ReleaseMetadata_IN_COLLECTION,
		rcpb.ReleaseMetadata_PRE_VALIDATE,
	} {
		for _, qty := range []int32{1, 2, 5} {
			for _, box := range []rcpb.ReleaseMetadata_BoxState{
				rcpb.ReleaseMetadata_BOX_UNKNOWN,
				rcpb.ReleaseMetadata_OUT_OF_BOX,
				rcpb.ReleaseMetadata_IN_THE_BOX,
			} {
				cases = append(cases, testCase{
					name:       "eligible_" + cat.String() + "_" + box.String(),
					rec:        baseRecord(cat, rcpb.ReleaseMetadata_FILE_12_INCH, 242017, 242017, box, qty, 0, 1700000000),
					wantMarked: true,
					wantDone:   false,
					wantOrder:  1700000000,
				})
			}
		}
	}

	// Ineligible FiledUnder values.
	for _, fu := range []rcpb.ReleaseMetadata_FileSize{
		rcpb.ReleaseMetadata_FILE_7_INCH,
		rcpb.ReleaseMetadata_FILE_CD,
		rcpb.ReleaseMetadata_FILE_TAPE,
		rcpb.ReleaseMetadata_FILE_DIGITAL,
		rcpb.ReleaseMetadata_FILE_UNKNOWN,
	} {
		cases = append(cases, testCase{
			name:       "ineligible_filed_under_" + fu.String(),
			rec:        baseRecord(rcpb.ReleaseMetadata_IN_COLLECTION, fu, 242017, 242017, rcpb.ReleaseMetadata_OUT_OF_BOX, 1, 0, 1700000000),
			wantMarked: false,
			wantDone:   false,
			wantOrder:  1700000000,
		})
	}

	// Ineligible FolderId (including when GoalFolder == 242017).
	cases = append(cases,
		testCase{
			name:       "ineligible_wrong_folder_with_goal_242017",
			rec:        baseRecord(rcpb.ReleaseMetadata_IN_COLLECTION, rcpb.ReleaseMetadata_FILE_12_INCH, 267116, 242017, rcpb.ReleaseMetadata_OUT_OF_BOX, 1, 0, 1700000000),
			wantMarked: false,
			wantDone:   false,
			wantOrder:  1700000000,
		},
		testCase{
			name:       "ineligible_zero_folder_with_goal_242017",
			rec:        baseRecord(rcpb.ReleaseMetadata_IN_COLLECTION, rcpb.ReleaseMetadata_FILE_12_INCH, 0, 242017, rcpb.ReleaseMetadata_OUT_OF_BOX, 1, 0, 1700000000),
			wantMarked: false,
			wantDone:   false,
			wantOrder:  1700000000,
		},
	)

	// Ineligible Categories.
	for _, cat := range []rcpb.ReleaseMetadata_Category{
		rcpb.ReleaseMetadata_SOLD_ARCHIVE,
		rcpb.ReleaseMetadata_LISTED_TO_SELL,
		rcpb.ReleaseMetadata_STAGED_TO_SELL,
		rcpb.ReleaseMetadata_PARENTS,
		rcpb.ReleaseMetadata_ARRIVED,
		rcpb.ReleaseMetadata_UNLISTENED,
		rcpb.ReleaseMetadata_SALE_ISSUE,
		rcpb.ReleaseMetadata_UNKNOWN,
	} {
		cases = append(cases, testCase{
			name:       "ineligible_category_" + cat.String(),
			rec:        baseRecord(cat, rcpb.ReleaseMetadata_FILE_12_INCH, 242017, 242017, rcpb.ReleaseMetadata_OUT_OF_BOX, 1, 0, 1700000000),
			wantMarked: false,
			wantDone:   false,
			wantOrder:  1700000000,
		})
	}

	// Score & completion checks.
	for _, score := range []int32{-5, -1, 0} {
		cases = append(cases, testCase{
			name:       "score_incomplete_in_collection",
			rec:        baseRecord(rcpb.ReleaseMetadata_IN_COLLECTION, rcpb.ReleaseMetadata_FILE_12_INCH, 242017, 242017, rcpb.ReleaseMetadata_OUT_OF_BOX, 1, score, 1700000000),
			wantMarked: true,
			wantDone:   false,
			wantOrder:  1700000000,
		})
	}
	for _, score := range []int32{1, 2, 3, 4, 5} {
		cases = append(cases,
			testCase{
				name:       "score_complete_pre_validate_not_done",
				rec:        baseRecord(rcpb.ReleaseMetadata_PRE_VALIDATE, rcpb.ReleaseMetadata_FILE_12_INCH, 242017, 242017, rcpb.ReleaseMetadata_OUT_OF_BOX, 1, score, 1700000000),
				wantMarked: true,
				wantDone:   false,
				wantOrder:  1700000000,
			},
			testCase{
				name:       "score_complete_in_collection_done",
				rec:        baseRecord(rcpb.ReleaseMetadata_IN_COLLECTION, rcpb.ReleaseMetadata_FILE_12_INCH, 242017, 242017, rcpb.ReleaseMetadata_OUT_OF_BOX, 1, score, 1700000000),
				wantMarked: true,
				wantDone:   true,
				wantOrder:  1700000000,
			},
		)
	}

	// Validation/listening/cleaning transit folders with GoalFolder == 242017.
	for _, folderID := range []int32{7651472, 9411766, 812802, 3386035} {
		for _, score := range []int32{0, 4} {
			cases = append(cases, testCase{
				name:       "eligible_transit_pre_validate_folder",
				rec:        baseRecord(rcpb.ReleaseMetadata_PRE_VALIDATE, rcpb.ReleaseMetadata_FILE_12_INCH, folderID, 242017, rcpb.ReleaseMetadata_OUT_OF_BOX, 1, score, 1700000000),
				wantMarked: true,
				wantDone:   false,
				wantOrder:  1700000000,
			})
		}
	}

	for _, cat := range []rcpb.ReleaseMetadata_Category{
		rcpb.ReleaseMetadata_VALIDATE,
		rcpb.ReleaseMetadata_IN_COLLECTION,
	} {
		cases = append(cases,
			testCase{
				name:       "transit_7651472_scored_done_" + cat.String(),
				rec:        baseRecord(cat, rcpb.ReleaseMetadata_FILE_12_INCH, 7651472, 242017, rcpb.ReleaseMetadata_OUT_OF_BOX, 1, 4, 1700000000),
				wantMarked: true,
				wantDone:   true,
				wantOrder:  1700000000,
			},
			testCase{
				name:       "transit_7651472_unscored_pending_" + cat.String(),
				rec:        baseRecord(cat, rcpb.ReleaseMetadata_FILE_12_INCH, 7651472, 242017, rcpb.ReleaseMetadata_OUT_OF_BOX, 1, 0, 1700000000),
				wantMarked: true,
				wantDone:   false,
				wantOrder:  1700000000,
			},
		)
	}

	// Ineligible records in transit or boxed folders.
	for _, goalID := range []int32{2259637, 0} {
		cases = append(cases, testCase{
			name:       "ineligible_transit_7651472_wrong_goal",
			rec:        baseRecord(rcpb.ReleaseMetadata_PRE_VALIDATE, rcpb.ReleaseMetadata_FILE_12_INCH, 7651472, goalID, rcpb.ReleaseMetadata_OUT_OF_BOX, 1, 0, 1700000000),
			wantMarked: false,
			wantDone:   false,
			wantOrder:  1700000000,
		})
	}
	cases = append(cases, testCase{
		name:       "ineligible_boxed_folder_with_goal_242017",
		rec:        baseRecord(rcpb.ReleaseMetadata_PRE_VALIDATE, rcpb.ReleaseMetadata_FILE_12_INCH, 3282985, 242017, rcpb.ReleaseMetadata_IN_THE_BOX, 1, 0, 1700000000),
		wantMarked: false,
		wantDone:   false,
		wantOrder:  1700000000,
	})
	for _, cat := range []rcpb.ReleaseMetadata_Category{
		rcpb.ReleaseMetadata_SOLD_ARCHIVE,
		rcpb.ReleaseMetadata_UNLISTENED,
		rcpb.ReleaseMetadata_ARRIVED,
	} {
		cases = append(cases, testCase{
			name:       "ineligible_transit_7651472_category_" + cat.String(),
			rec:        baseRecord(cat, rcpb.ReleaseMetadata_FILE_12_INCH, 7651472, 242017, rcpb.ReleaseMetadata_OUT_OF_BOX, 1, 0, 1700000000),
			wantMarked: false,
			wantDone:   false,
			wantOrder:  1700000000,
		})
	}

	// Never listened and nil record.
	cases = append(cases,
		testCase{
			name:       "never_listened_zero_order",
			rec:        baseRecord(rcpb.ReleaseMetadata_IN_COLLECTION, rcpb.ReleaseMetadata_FILE_12_INCH, 242017, 242017, rcpb.ReleaseMetadata_OUT_OF_BOX, 1, 0, 0),
			wantMarked: true,
			wantDone:   false,
			wantOrder:  0,
		},
		testCase{
			name:       "nil_record",
			rec:        nil,
			wantMarked: false,
			wantDone:   false,
			wantOrder:  0,
		},
	)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var order float64
			marked, done, order := s.filter(tc.rec)
			if marked != tc.wantMarked || done != tc.wantDone || order != tc.wantOrder {
				t.Fatalf("filter() = (%v, %v, %v), want (%v, %v, %v)", marked, done, order, tc.wantMarked, tc.wantDone, tc.wantOrder)
			}
		})
	}

	// Ordering precision: 1 second apart timestamps must remain distinct in float64.
	r1 := baseRecord(rcpb.ReleaseMetadata_IN_COLLECTION, rcpb.ReleaseMetadata_FILE_12_INCH, 242017, 242017, rcpb.ReleaseMetadata_OUT_OF_BOX, 1, 0, 1700000000)
	r2 := baseRecord(rcpb.ReleaseMetadata_IN_COLLECTION, rcpb.ReleaseMetadata_FILE_12_INCH, 242017, 242017, rcpb.ReleaseMetadata_OUT_OF_BOX, 1, 0, 1700000001)
	_, _, o1 := s.filter(r1)
	_, _, o2 := s.filter(r2)
	if o1 != 1700000000 || o2 != 1700000001 || !(o1 < o2) {
		t.Fatalf("precision loss in float64 ordering: o1=%v o2=%v", o1, o2)
	}
}
