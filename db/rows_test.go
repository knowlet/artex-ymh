package db

import (
	"errors"
	"reflect"
	"testing"
)

type collectRowsFixture struct {
	values    []int64
	index     int
	scanErr   error
	scanErrAt int
	rowsErr   error
}

func (r *collectRowsFixture) Next() bool {
	r.index++
	return r.index <= len(r.values)
}

func (r *collectRowsFixture) Scan(dest ...any) error {
	if r.scanErr != nil && r.index == r.scanErrAt {
		return r.scanErr
	}
	*dest[0].(*int64) = r.values[r.index-1]
	return nil
}

func (r *collectRowsFixture) Err() error { return r.rowsErr }

func TestCollectRowsResultContract(t *testing.T) {
	scanErr := errors.New("scan failed")
	rowsErr := errors.New("cursor failed")
	for _, tc := range []struct {
		name    string
		rows    collectRowsFixture
		initial []int64
		want    []int64
		wantErr error
	}{
		{name: "nil empty"},
		{name: "non-nil empty", initial: []int64{}, want: []int64{}},
		{name: "preserves order", rows: collectRowsFixture{values: []int64{9, 2, 7}}, want: []int64{9, 2, 7}},
		{name: "scan error discards partial result", rows: collectRowsFixture{values: []int64{9, 2}, scanErr: scanErr, scanErrAt: 2}, wantErr: scanErr},
		{name: "cursor error retains partial result", rows: collectRowsFixture{values: []int64{9, 2}, rowsErr: rowsErr}, want: []int64{9, 2}, wantErr: rowsErr},
		{name: "cursor error preserves non-nil empty", rows: collectRowsFixture{rowsErr: rowsErr}, initial: []int64{}, want: []int64{}, wantErr: rowsErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := collectRows(&tc.rows, tc.initial, scanValue[int64])
			if !reflect.DeepEqual(got, tc.want) || !errors.Is(err, tc.wantErr) {
				t.Fatalf("collectRows = (%#v, %v); want (%#v, %v)", got, err, tc.want, tc.wantErr)
			}
		})
	}
}
