package model

import (
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// The trigger is part of the wallet ledger: a matched opening and closing
// balance alone cannot detect offsetting unclassified historic movements.
const refundChangeTrigger = "kkai_wallet_refund_quota_change_v1"
const refundCaptureInsert = "INSERT INTO wallet_refund_funding_changes(user_id,before_quota,after_quota,kind,reference) SELECT NEW.id,OLD.quota,NEW.quota,'','' WHERE NEW.quota <> OLD.quota AND EXISTS (SELECT 1 FROM wallet_refund_funding_accounts WHERE user_id=NEW.id)"

func WalletRefundTriggerDDL(dialect string) ([]string, error) {
	switch dialect {
	case "sqlite":
		return []string{"CREATE TRIGGER " + refundChangeTrigger + " AFTER UPDATE OF quota ON users FOR EACH ROW BEGIN " + refundCaptureInsert + "; END"}, nil
	case "mysql":
		return []string{"CREATE TRIGGER " + refundChangeTrigger + " AFTER UPDATE ON users FOR EACH ROW " + refundCaptureInsert}, nil
	case "postgres":
		return []string{
			"CREATE FUNCTION " + refundChangeTrigger + "() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN " + refundCaptureInsert + "; RETURN NEW; END $$",
			"CREATE TRIGGER " + refundChangeTrigger + " AFTER UPDATE OF quota ON users FOR EACH ROW EXECUTE PROCEDURE " + refundChangeTrigger + "()",
		}, nil
	default:
		return nil, ErrWalletRefundFunding
	}
}

func WalletRefundTriggerInstalled(db *gorm.DB) (bool, error) {
	if db == nil {
		return false, ErrWalletRefundFunding
	}
	var body string
	switch db.Dialector.Name() {
	case "sqlite":
		if err := db.Raw("SELECT sql FROM sqlite_master WHERE type='trigger' AND name=? AND tbl_name='users'", refundChangeTrigger).Scan(&body).Error; err != nil {
			return false, err
		}
	case "mysql":
		if err := db.Raw("SELECT action_statement FROM information_schema.triggers WHERE trigger_schema=DATABASE() AND event_object_table='users' AND trigger_name=? AND action_timing='AFTER' AND event_manipulation='UPDATE'", refundChangeTrigger).Scan(&body).Error; err != nil {
			return false, err
		}
	case "postgres":
		if err := db.Raw(`SELECT p.prosrc FROM pg_trigger t
JOIN pg_proc p ON p.oid=t.tgfoid
JOIN pg_class c ON c.oid=t.tgrelid AND c.relnamespace=p.pronamespace
JOIN pg_attribute a ON a.attrelid=t.tgrelid AND a.attname='quota' AND NOT a.attisdropped
WHERE t.tgrelid=to_regclass('users') AND t.tgname=? AND t.tgenabled IN ('O','A')
AND t.tgtype=17 AND t.tgattr::text=a.attnum::text AND t.tgqual IS NULL
AND p.proname=? AND NOT p.prosecdef`, refundChangeTrigger, refundChangeTrigger).Scan(&body).Error; err != nil {
			return false, err
		}
	default:
		return false, ErrWalletRefundFunding
	}
	if body == "" {
		return false, nil
	}
	ddl, err := WalletRefundTriggerDDL(db.Dialector.Name())
	if err != nil {
		return false, err
	}
	expected := refundCaptureInsert
	switch db.Dialector.Name() {
	case "sqlite":
		expected = ddl[0]
	case "postgres":
		expected = "BEGIN " + refundCaptureInsert + "; RETURN NEW; END "
	}
	// MySQL can normalize identifier delimiters when persisting the trigger.
	normalize := func(s string) string {
		return strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(s, "`", "")), " "))
	}
	if normalize(body) != normalize(expected) {
		return false, fmt.Errorf("%w: unexpected wallet balance trigger", ErrWalletRefundFunding)
	}
	return true, nil
}

func InstallWalletRefundTrigger(db *gorm.DB) error {
	installed, err := WalletRefundTriggerInstalled(db)
	if err != nil || installed {
		return err
	}
	ddl, err := WalletRefundTriggerDDL(db.Dialector.Name())
	if err != nil {
		return err
	}
	for _, sql := range ddl {
		if err := db.Exec(sql).Error; err != nil {
			return err
		}
	}
	installed, err = WalletRefundTriggerInstalled(db)
	if err != nil {
		return err
	}
	if !installed {
		return errors.New("wallet balance trigger installation incomplete")
	}
	return nil
}
