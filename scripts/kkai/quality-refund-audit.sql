\set ON_ERROR_STOP on
-- Read-only triage for gpt-quality-v2. Pass start_ms and end_ms (exclusive).
-- Continue with after_id set to the last charge_id, including unflagged rows.
\if :{?after_id}
\else
\set after_id ''
\endif
BEGIN TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL statement_timeout = '8s';
SET LOCAL lock_timeout = '500ms';

WITH page AS (
    SELECT c.*
    FROM quality_charges c
    WHERE tenant_id = 0 AND charge_id > :'after_id'
      AND COALESCE(NULLIF(settled_at_ms, 0), updated_at_ms) >= :'start_ms'::bigint
      AND COALESCE(NULLIF(settled_at_ms, 0), updated_at_ms) < :'end_ms'::bigint
    ORDER BY charge_id LIMIT 500
)
SELECT c.charge_id, c.source, c.state, i.state AS item_state,
       c.charged_quota, c.other_refunded_quota, c.refunded_quota,
       b.business_paid, g.guarantee_paid, b.covered,
       array_remove(ARRAY[
           CASE WHEN c.other_refunded_quota < 0 OR c.refunded_quota < 0 OR
               c.other_refunded_quota::numeric + c.refunded_quota > c.charged_quota
               OR b.business_paid + g.guarantee_paid > c.charged_quota THEN 'over_refund' END,
           CASE WHEN c.refunded_quota <> g.guarantee_paid OR g.bad OR
               (c.refunded_quota > 0 AND (i.state IS DISTINCT FROM 'credited' OR
                c.charged_quota - c.other_refunded_quota <> c.refunded_quota))
               OR (i.state = 'credited' AND c.refunded_quota = 0) THEN 'credit_mismatch' END,
           CASE WHEN c.other_refunded_quota <> b.business_paid OR b.bad OR b.covered > c.refunded_quota
               THEN 'correction_mismatch' END,
           CASE WHEN c.refunded_quota > 0 AND (o.quota IS DISTINCT FROM c.refunded_quota
               OR o.user_id IS DISTINCT FROM c.user_id OR o.statement_id IS DISTINCT FROM i.statement_id)
               OR c.refunded_quota = 0 AND o.charge_id IS NOT NULL THEN 'outbox_mismatch' END,
           CASE WHEN o.pending THEN 'delivery_pending' END,
           CASE WHEN c.state = 'review' OR i.state = 'review' THEN 'review' END,
           CASE WHEN c.key_review_reason <> '' OR c.key_restored_quota > c.key_charged_quota
               THEN 'key_review' END,
           CASE WHEN c.state = 'awaiting_charge' THEN 'open_reservation' END,
           CASE WHEN c.state = 'settled' AND c.gpt AND c.group_uid <> ''
                 AND c.charged_quota > c.other_refunded_quota AND c.refunded_quota = 0
                 AND EXISTS (SELECT 1 FROM quality_events e WHERE e.tenant_id = 0
                     AND e.group_uid = c.group_uid AND e.start_at_ms <= c.sent_at_ms
                     AND (e.end_at_ms = 0 OR c.sent_at_ms < e.end_at_ms))
               THEN 'unpaid_in_event' END,
           CASE WHEN c.review_reason = 'dispatch_verified' AND NOT EXISTS (
               SELECT 1 FROM quality_dispatch_proofs d WHERE d.charge_id = c.charge_id
                    AND d.attempt = c.attempt AND d.sent_at_ms = c.sent_at_ms AND d.user_id = c.user_id
                    AND d.group_uid = c.group_uid AND d.business_key = c.business_key)
               THEN 'missing_dispatch_proof' END,
           CASE WHEN c.source = 'subscription' AND c.charged_quota > 0
               AND (c.business_key LIKE 'task:%' OR c.business_key LIKE 'image:%')
               AND NOT EXISTS (SELECT 1 FROM quality_async_fundings f
                    WHERE f.tenant_id = 0 AND f.business_key = c.business_key AND f.state = 'settled'
                    AND f.charge_id = c.charge_id AND f.user_id = c.user_id AND f.subscription_id = c.account_id
                    AND f.quota = c.charged_quota AND f.epoch = c.epoch AND f.prior_epoch_quota = c.prior_epoch_quota)
               THEN 'missing_epoch_proof' END
       ], NULL) AS flags
FROM page c
LEFT JOIN quality_refund_items i ON i.tenant_id = 0 AND i.charge_id = c.charge_id
LEFT JOIN quality_outboxes o ON o.tenant_id = 0 AND o.charge_id = c.charge_id
CROSS JOIN LATERAL (
    SELECT COALESCE(sum(quota), 0) AS guarantee_paid,
           bool_or(tenant_id <> 0 OR user_id <> c.user_id OR item_id IS DISTINCT FROM i.item_id
                   OR batch_id IS DISTINCT FROM i.batch_id OR quota <= 0) AS bad
    FROM quality_credits WHERE charge_id = c.charge_id
) g
CROSS JOIN LATERAL (
    SELECT COALESCE(sum(quota), 0) AS business_paid, COALESCE(sum(covered_quota), 0) AS covered,
           bool_or(tenant_id <> 0 OR user_id <> c.user_id OR quota < 0 OR covered_quota < 0
                   OR (quota = 0) = (covered_quota = 0)) AS bad
    FROM quality_business_refunds WHERE charge_id = c.charge_id
) b
ORDER BY c.charge_id;

-- A legacy writer can leave a receipt without an atomic charge. The count
-- describes the entire requested interval and should not be summed over pages.
SELECT count(*) FILTER (WHERE NOT r.atomic) AS non_atomic_receipts,
       count(*) FILTER (WHERE r.atomic AND (c.charge_id IS NULL OR c.user_id <> r.user_id
           OR c.charged_quota <> r.charged_quota OR c.source <> r.source)) AS unbound_receipts
FROM quality_billing_receipts r
LEFT JOIN quality_charges c ON c.tenant_id = 0 AND c.business_key = r.business_key
WHERE r.tenant_id = 0 AND r.charged_quota > 0
  AND r.settled_at_ms >= :'start_ms'::bigint AND r.settled_at_ms < :'end_ms'::bigint;
-- Some tasks settled outside coverage. Their correction receipts have
-- no quality charge row. Count their Key-only reviews independently.
SELECT count(DISTINCT charge_id) AS standalone_key_reviews
FROM quality_business_refunds
WHERE tenant_id = 0 AND charge_id LIKE 'async:task:%' AND key_review_reason <> ''
  AND created_at_ms >= :'start_ms'::bigint AND created_at_ms < :'end_ms'::bigint;
ROLLBACK;
