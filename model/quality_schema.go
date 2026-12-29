package model

import (
	"database/sql"

	"gorm.io/gorm"
	"gorm.io/gorm/migrator"
)

// PostgreSQL's GORM GetIndexes query joins attributes with ANY(indkey)
// without ordering the rows. Read the key positions explicitly, scoped to
// the relation selected by the connection's search path.
func qualityIndexes(db *gorm.DB, table string, model any) ([]gorm.Index, error) {
	if db.Dialector.Name() != "postgres" {
		return db.Migrator().GetIndexes(model)
	}
	var rows []struct {
		Name       string
		IsUnique   bool
		IsPrimary  bool
		ColumnName string
	}
	err := db.Raw(`SELECT idx.relname AS name, i.indisunique AS is_unique, i.indisprimary AS is_primary, a.attname AS column_name
FROM pg_catalog.pg_index i
JOIN pg_catalog.pg_class idx ON idx.oid = i.indexrelid
JOIN pg_catalog.pg_am am ON am.oid = idx.relam
JOIN LATERAL unnest(i.indkey) WITH ORDINALITY k(attnum, position) ON true
JOIN pg_catalog.pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
WHERE i.indrelid = pg_catalog.to_regclass(?) AND i.indisvalid AND i.indisready AND i.indimmediate
  AND i.indpred IS NULL AND i.indexprs IS NULL AND am.amname = 'btree'
  AND COALESCE((to_jsonb(i)->>'indnkeyatts')::int, i.indnatts) = i.indnatts
ORDER BY i.indexrelid, k.position`, table).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	var indexes []gorm.Index
	var previous *migrator.Index
	for _, row := range rows {
		if previous == nil || previous.NameValue != row.Name {
			previous = &migrator.Index{TableName: table, NameValue: row.Name,
				PrimaryKeyValue: sql.NullBool{Bool: row.IsPrimary, Valid: true},
				UniqueValue:     sql.NullBool{Bool: row.IsUnique, Valid: true}}
			indexes = append(indexes, previous)
		}
		previous.ColumnList = append(previous.ColumnList, row.ColumnName)
	}
	return indexes, nil
}
