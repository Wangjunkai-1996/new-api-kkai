-- PostgreSQL 12+ / psql. A standalone maintenance operation, never run at startup.
-- Default invocation is read-only. Supply start_ms and end_ms as a half-open
-- dispatch window. Only an independently authorized operator may apply an
-- exact preview by passing apply=on and the matching expected_count and expected_digest.
\set ON_ERROR_STOP on
\if :{?apply}
\else
  \set apply off
\endif
\if :apply
  BEGIN ISOLATION LEVEL SERIALIZABLE;
\else
  BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
\endif
SET LOCAL statement_timeout='5s';
SET LOCAL lock_timeout='250ms';
SET LOCAL idle_in_transaction_session_timeout='15s';

-- A closed period only. Refuse live traffic, unresolved debits, cross-group
-- placeholders, and anything owned by quality funding or under review.
SELECT :'start_ms'::bigint > 0 AND :'end_ms'::bigint > :'start_ms'::bigint
    AND :'end_ms'::numeric - :'start_ms'::numeric <= 86400000
    AND :'end_ms'::numeric <= extract(epoch FROM transaction_timestamp()) * 1000 - 7200000 AS closed_window
\gset
\if :closed_window
\else
  ROLLBACK;
  \echo 'Invalid or still open window'
  \quit
\endif

WITH eligible AS (
    SELECT c.charge_id,c.updated_at_ms,c.user_id,c.request_id,i.item_id,w.final_quota
    FROM quality_charges c
    JOIN quality_refund_items i ON i.tenant_id=c.tenant_id AND i.charge_id=c.charge_id AND i.user_id=c.user_id
    JOIN wallet_refund_usages w ON w.request_id=c.request_id AND w.user_id=c.user_id
    WHERE c.tenant_id=0 AND c.group_uid<>'' AND c.gpt=false AND c.source='wallet'
      AND c.business_key='relay:' || c.request_id AND c.request_id<>''
      AND c.sent_at_ms>=:'start_ms'::bigint AND c.sent_at_ms<:'end_ms'::bigint
      AND c.updated_at_ms <= extract(epoch FROM transaction_timestamp()) * 1000 - 7200000
      AND c.state='awaiting_charge' AND c.settled_at_ms=0 AND c.wallet_usage_id=''
      AND c.review_reason='' AND c.key_review_reason='' AND c.tracked=false
      AND c.reserved_quota=0 AND c.assessed_quota=0 AND c.charged_quota=0
      AND c.other_refunded_quota=0 AND c.refunded_quota=0
      AND c.key_charged_quota=0 AND c.key_used_quota=0 AND c.key_restored_quota=0
      AND i.sent_at_ms=c.sent_at_ms AND i.state='excluded' AND i.reason='non_gpt'
      AND i.pending_quota=0 AND i.batch_id='' AND i.statement_id=''
      AND w.state='settle' AND w.final_quota>0
      AND NOT EXISTS (SELECT 1 FROM quality_billing_receipts b WHERE b.tenant_id=0 AND b.business_key=c.business_key)
      AND NOT EXISTS (SELECT 1 FROM quality_reviews r WHERE r.tenant_id=0 AND r.charge_id=c.charge_id)
      AND NOT EXISTS (SELECT 1 FROM quality_credits cr WHERE cr.tenant_id=0 AND cr.charge_id=c.charge_id)
    LIMIT 501
), preview AS (
    SELECT count(*) AS eligible, count(*)>500 AS narrow_window,
           encode(sha256(convert_to(string_agg(row_to_json(e)::text, E'\n' ORDER BY charge_id), 'UTF8')), 'hex') AS digest
    FROM eligible e
)
\if :apply
, changed AS (
    UPDATE quality_charges c SET state='excluded',
        updated_at_ms=floor(extract(epoch FROM transaction_timestamp()) * 1000)::bigint
    FROM eligible e WHERE c.charge_id=e.charge_id AND c.state='awaiting_charge'
      AND (SELECT eligible=:'expected_count'::integer AND digest=:'expected_digest' FROM preview)
      AND :'expected_count'::integer BETWEEN 1 AND 500
    RETURNING 1
)
SELECT count(*) AS changed, count(*)=:'expected_count'::integer AND count(*) BETWEEN 1 AND 500 AS matched FROM changed
\gset
\if :matched
  COMMIT;
  \echo 'Excluded non-GPT dispatches:' :changed
\else
  ROLLBACK;
  \echo 'No changes. Preview again before any retry.'
\endif
\else
SELECT * FROM preview;
ROLLBACK;
\endif
