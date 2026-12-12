package store

import "database/sql"

// collectRows drains rows, applies scan to each row, and always closes the
// result set. It centralises the Close/Err handling shared by every List
// method so new queries cannot forget either step.
func collectRows[T any](rows *sql.Rows, scan func(interface{ Scan(...any) error }) (T, error)) ([]T, error) {
	defer rows.Close()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// scanString scans a single text column.
func scanString(scanner interface{ Scan(...any) error }) (string, error) {
	var v string
	if err := scanner.Scan(&v); err != nil {
		return "", err
	}
	return v, nil
}
