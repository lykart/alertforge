package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"strings"
)

type TransferReport struct {
	Rows     map[string]int64 `json:"rows"`
	Total    int64            `json:"total"`
	Verified bool             `json:"verified"`
}

type transferTable struct {
	name, columns, order string
}

// Parent rows precede children. Text keys must sort identically on both engines.
var transferTables = []transferTable{
	{"storage_meta", "singleton,schema_version,last_sequence,pending_bytes,dropped,first_gap_ns,last_gap_ns,last_decision,last_notification", "singleton"},
	{"alert_state", "fingerprint,deadline_ns,snapshot", `fingerprint COLLATE "C"`},
	{"alert_identities", "fingerprint,source_id,labels", `fingerprint COLLATE "C"`},
	{"alert_occurrences", "id,fingerprint,start_ns,revision,snapshot", `id COLLATE "C"`},
	{"alert_changes", "seq,occurrence_id,revision,kind,observed_ns,schema_version,snapshot", "seq"},
	{"history_outbox", "seq,payload,size_bytes", "seq"},
	{"incident_decisions", "seq,incident_id,state,updated_ns,is_latest,reason,snapshot,size_bytes", "seq"},
	{"notification_checkpoint", "singleton,snapshot,next_ns,suppression_ns", "singleton"},
	{"notifications", "seq,id,group_id,status,updated_ns,due_ns,attempts,snapshot,size_bytes", "seq"},
	{"silence_revisions", "id,revision,is_latest,expired,end_ns,snapshot", `id COLLATE "C",revision`},
	{"adapter_checkpoints", "adapter,snapshot", `adapter COLLATE "C"`},
	{"event_receipts", "source_id,event_type,external_id,digest,occurred_ns", `source_id COLLATE "C",event_type COLLATE "C",external_id COLLATE "C"`},
	{"event_sources", "source_id,seen_ns,event_ns", `source_id COLLATE "C"`},
	{"event_log", "seq,source_id,event_type,external_id,occurred_ns,observed_ns,weight,labels", "seq"},
	{"event_daily", "day_utc,source_id,event_type,total,weight,distinct_count,capped,hashes", `day_utc COLLATE "C",source_id COLLATE "C",event_type COLLATE "C"`},
	{"admin_audit", "seq,at_ns,actor,action,resource,revision", "seq"},
}

// Transfer copies an offline, co-located store into a freshly migrated database.
func Transfer(ctx context.Context, from, to Config) (TransferReport, error) {
	sqlite := func(c Config) bool { return c.SQLitePath != "" && c.PostgresDSN == "" }
	postgres := func(c Config) bool { return c.SQLitePath == "" && c.PostgresDSN != "" }
	valid := sqlite(from) && postgres(to) || postgres(from) && sqlite(to)
	if !valid {
		return TransferReport{}, errors.New("transfer requires one SQLite and one PostgreSQL database without split storage")
	}
	return transferStores(ctx, from, to)
}

func transferStores(ctx context.Context, from, to Config) (TransferReport, error) {
	src, err := OpenReadOnly(ctx, from)
	if err != nil {
		return TransferReport{}, postgresStorageError(ctx, "cannot open transfer source; check access and migrations")
	}
	defer func() { _ = src.Close() }()
	// Check an existing SQLite file before opening it with create permissions.
	if to.SQLitePath != "" {
		probe, err := OpenReadOnly(ctx, to)
		if err != nil {
			return TransferReport{}, postgresStorageError(ctx, "transfer destination requires an existing migrated SQLite database")
		}
		_ = probe.Close()
	}
	dst, err := openStorage(to, false)
	if err != nil {
		return TransferReport{}, postgresStorageError(ctx, "cannot open transfer destination")
	}
	defer func() { _ = dst.Close() }()
	if err := dst.Ready(ctx); err != nil {
		return TransferReport{}, postgresStorageError(ctx, "check transfer destination access and migrations")
	}

	read, err := src.state.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return TransferReport{}, postgresStorageError(ctx, "cannot start transfer snapshot")
	}
	defer func() { _ = read.Rollback() }()
	write, err := dst.state.BeginTx(ctx, nil)
	if err != nil {
		return TransferReport{}, postgresStorageError(ctx, "cannot start transfer transaction")
	}
	defer func() { _ = write.Rollback() }()
	if err := prepareTransfer(ctx, read, write, to.PostgresDSN != ""); err != nil {
		return TransferReport{}, err
	}

	report := TransferReport{Rows: make(map[string]int64)}
	for _, table := range transferTables {
		count, err := table.copyRows(ctx, read, write, from.SQLitePath != "")
		if err != nil {
			return TransferReport{}, postgresStorageError(ctx, "cannot copy "+table.name)
		}
		report.Rows[table.name] = count
		report.Total += count
	}
	for _, table := range transferTables {
		if !table.matches(ctx, read, write, from.SQLitePath != "", to.SQLitePath != "", report.Rows[table.name]) {
			return TransferReport{}, postgresStorageError(ctx, "transfer verification failed for "+table.name)
		}
	}
	if err := write.Commit(); err != nil {
		return TransferReport{}, postgresStorageError(ctx, "cannot commit transfer")
	}
	report.Verified = true
	return report, nil
}

func prepareTransfer(ctx context.Context, src, dst *sql.Tx, postgres bool) error {
	var valid bool
	err := src.QueryRowContext(ctx, `SELECT schema_version = $1 AND pending_bytes = 0
		AND NOT EXISTS (SELECT 1 FROM history_outbox) FROM storage_meta WHERE singleton = 1`, storageSchemaVersion).Scan(&valid)
	if err != nil || !valid {
		return postgresStorageError(ctx, "transfer requires a migrated source without pending split history")
	}
	if postgres {
		names := make([]string, len(transferTables))
		for i, table := range transferTables {
			names[i] = table.name
		}
		if _, err := dst.ExecContext(ctx, "LOCK TABLE "+strings.Join(names, ",")+" IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return postgresStorageError(ctx, "cannot lock transfer destination")
		}
	}
	for _, table := range transferTables[1:] {
		var occupied bool
		if err := dst.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM "+table.name+")").Scan(&occupied); err != nil || occupied {
			return postgresStorageError(ctx, "transfer requires an empty migrated destination: "+table.name)
		}
	}
	result, err := dst.ExecContext(ctx, `DELETE FROM storage_meta WHERE singleton = 1 AND schema_version = $1
		AND last_sequence = 0 AND pending_bytes = 0 AND dropped = 0 AND first_gap_ns IS NULL
		AND last_gap_ns IS NULL AND last_decision = 0 AND last_notification = 0`, storageSchemaVersion)
	if err != nil {
		return postgresStorageError(ctx, "cannot prepare transfer metadata")
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.New("transfer requires fresh destination metadata")
	}
	return nil
}

func (t transferTable) query(ctx context.Context, tx *sql.Tx, sqlite bool) (*sql.Rows, error) {
	order := t.order
	if sqlite {
		order = strings.ReplaceAll(order, ` COLLATE "C"`, " COLLATE BINARY")
	}
	return tx.QueryContext(ctx, "SELECT "+t.columns+" FROM "+t.name+" ORDER BY "+order)
}

// SQLite returns integers for BOOLEAN columns; scan them through database/sql.
func (t transferTable) scanner() ([]any, func(*sql.Rows) error) {
	columns := strings.Split(t.columns, ",")
	values := make([]any, len(columns))
	targets := make([]any, len(columns))
	for i := range columns {
		targets[i] = &values[i]
	}
	return values, func(rows *sql.Rows) error {
		if err := rows.Scan(targets...); err != nil {
			return err
		}
		for i, column := range columns {
			switch values[i].(type) {
			case nil, int64, string, bool:
			default:
				return errors.New("unexpected transfer data type")
			}
			switch column {
			case "is_latest", "expired", "capped":
				b, err := driver.Bool.ConvertValue(values[i])
				if err != nil {
					return err
				}
				values[i] = b
			}
		}
		return nil
	}
}

func (t transferTable) copyRows(ctx context.Context, src, dst *sql.Tx, sqlite bool) (int64, error) {
	rows, err := t.query(ctx, src, sqlite)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	values, scan := t.scanner()
	params := make([]string, len(values))
	for i := range params {
		params[i] = fmt.Sprintf("$%d", i+1)
	}
	stmt, err := dst.PrepareContext(ctx, "INSERT INTO "+t.name+" ("+t.columns+") VALUES ("+strings.Join(params, ",")+")")
	if err != nil {
		return 0, err
	}
	defer func() { _ = stmt.Close() }()
	var count int64
	for rows.Next() {
		if err := scan(rows); err != nil {
			return 0, err
		}
		if _, err := stmt.ExecContext(ctx, values...); err != nil {
			return 0, err
		}
		count++
	}
	return count, rows.Err()
}

func (t transferTable) matches(ctx context.Context, src, dst *sql.Tx, srcSQLite, dstSQLite bool, count int64) bool {
	left, err := t.query(ctx, src, srcSQLite)
	if err != nil {
		return false
	}
	defer func() { _ = left.Close() }()
	right, err := t.query(ctx, dst, dstSQLite)
	if err != nil {
		return false
	}
	defer func() { _ = right.Close() }()
	a, scanA := t.scanner()
	b, scanB := t.scanner()
	for range count {
		if !left.Next() || !right.Next() || scanA(left) != nil || scanB(right) != nil || !slices.Equal(a, b) {
			return false
		}
	}
	return !left.Next() && !right.Next() && left.Err() == nil && right.Err() == nil
}
