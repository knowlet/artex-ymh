package db

type rowScanner = interface{ Scan(...any) error }

type rowIterator interface {
	rowScanner
	Next() bool
	Err() error
}

// collectRows keeps the caller's empty-slice representation and row order.
// Scan failures discard the result; iteration failures retain the scanned rows.
// The caller owns Close, including any transaction-specific close handling.
func collectRows[T any](rows rowIterator, out []T, scan func(rowScanner) (T, error)) ([]T, error) {
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func scanValue[T any](row rowScanner) (T, error) {
	var value T
	err := row.Scan(&value)
	return value, err
}
