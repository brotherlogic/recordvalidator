package main

import (
	"testing"

	rcpb "github.com/brotherlogic/recordcollection/proto"
	pb "github.com/brotherlogic/recordvalidator/proto"
	"google.golang.org/protobuf/proto"
)

func TestSchemeOrderingV2RoundTrip(t *testing.T) {
	t.Run("preserves_distinct_unix_timestamps_and_legacy_ordering", func(t *testing.T) {
		orig := &pb.Scheme{
			Name:     "fill_package_score",
			Ordering: map[int64]float32{10: 1.5},
			OrderingV2: map[int64]float64{
				1: 0,
				2: 1700000000,
				3: 1700000001,
			},
		}

		data, err := proto.Marshal(orig)
		if err != nil {
			t.Fatalf("proto.Marshal failed: %v", err)
		}

		var got pb.Scheme
		if err := proto.Unmarshal(data, &got); err != nil {
			t.Fatalf("proto.Unmarshal failed: %v", err)
		}

		if got.GetOrderingV2()[1] != 0 {
			t.Errorf("OrderingV2[1] = %v, want 0", got.GetOrderingV2()[1])
		}
		if got.GetOrderingV2()[2] != 1700000000 {
			t.Errorf("OrderingV2[2] = %v, want 1700000000", got.GetOrderingV2()[2])
		}
		if got.GetOrderingV2()[3] != 1700000001 {
			t.Errorf("OrderingV2[3] = %v, want 1700000001", got.GetOrderingV2()[3])
		}
		if got.GetOrderingV2()[2] == got.GetOrderingV2()[3] {
			t.Errorf("OrderingV2 lost precision between consecutive timestamps: %v == %v", got.GetOrderingV2()[2], got.GetOrderingV2()[3])
		}
		if diff := got.GetOrderingV2()[3] - got.GetOrderingV2()[2]; diff != 1 {
			t.Errorf("OrderingV2[3] - OrderingV2[2] = %v, want 1", diff)
		}
		if got.GetOrdering()[10] != 1.5 {
			t.Errorf("Ordering[10] = %v, want 1.5", got.GetOrdering()[10])
		}
	})

	t.Run("legacy_scheme_without_ordering_v2", func(t *testing.T) {
		orig := &pb.Scheme{
			Name:     "keepers",
			Ordering: map[int64]float32{42: 123.5},
		}

		data, err := proto.Marshal(orig)
		if err != nil {
			t.Fatalf("proto.Marshal failed: %v", err)
		}

		var got pb.Scheme
		if err := proto.Unmarshal(data, &got); err != nil {
			t.Fatalf("proto.Unmarshal failed: %v", err)
		}

		if got.GetOrdering()[42] != 123.5 {
			t.Errorf("Ordering[42] = %v, want 123.5", got.GetOrdering()[42])
		}
		if len(got.GetOrderingV2()) != 0 {
			t.Errorf("len(OrderingV2) = %d, want 0", len(got.GetOrderingV2()))
		}
	})
}

func TestReleaseMetadataPackageScore(t *testing.T) {
	tests := []struct {
		name string
		meta *rcpb.ReleaseMetadata
		want int32
	}{
		{
			name: "unset",
			meta: &rcpb.ReleaseMetadata{},
			want: 0,
		},
		{
			name: "zero",
			meta: &rcpb.ReleaseMetadata{PackageScore: 0},
			want: 0,
		},
		{
			name: "negative_unset_sentinel",
			meta: &rcpb.ReleaseMetadata{PackageScore: -1},
			want: -1,
		},
		{
			name: "positive_mid",
			meta: &rcpb.ReleaseMetadata{PackageScore: 3},
			want: 3,
		},
		{
			name: "positive_max",
			meta: &rcpb.ReleaseMetadata{PackageScore: 5},
			want: 5,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.meta.GetPackageScore(); got != tc.want {
				t.Errorf("GetPackageScore() = %d, want %d", got, tc.want)
			}
		})
	}
}
