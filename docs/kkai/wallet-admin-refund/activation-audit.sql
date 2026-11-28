-- Run on the production PostgreSQL primary using its approved read-only identity.
-- Set cutover_epoch to the UTC epoch second when enrollment was enabled.
BEGIN TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL statement_timeout = '15s';
SET LOCAL lock_timeout = '2s';

-- A stored opening digest identifies an account opened from historical evidence.
SELECT count(*) AS enrolled, count(*) FILTER (WHERE opening_digest <> '') AS historical_openings
FROM wallet_refund_funding_accounts;
SELECT count(*) AS unclassified, count(DISTINCT user_id) AS affected_users
FROM wallet_refund_funding_changes WHERE kind = '';
SELECT count(*) AS open_receipts, count(DISTINCT user_id) AS affected_users
FROM wallet_refund_usages WHERE state = 'reserved' OR unfunded_quota > 0;

WITH legacy_tasks AS (
    SELECT user_id, status, private_data::json ->> 'billing_source' AS source,
           private_data::json ->> 'billing_state' AS billing,
           private_data::json ->> 'billing_target_quota' AS target
    FROM tasks WHERE tenant_id = 0 AND created_at <= :'cutover_epoch'::bigint
)
SELECT count(*) AS unresolved_tasks, count(DISTINCT user_id) AS affected_users,
       count(*) FILTER (WHERE status = 'UNKNOWN') AS unknown_tasks
FROM legacy_tasks
WHERE COALESCE(source, '') NOT IN ('subscription', 'membership')
  AND (COALESCE(status, '') NOT IN ('SUCCESS', 'FAILURE')
       OR billing IN ('pending', 'reserved', 'dispatching', 'accepted', 'ambiguous')
       OR target IS NOT NULL);
SELECT count(*) AS unresolved_images, count(DISTINCT user_id) AS affected_users
FROM kkai_image_generations
WHERE created_at <= :'cutover_epoch'::bigint AND COALESCE(billing_source, '') NOT IN ('subscription', 'membership')
  AND COALESCE(billing_state, '') NOT IN ('settled', 'refunded');
SELECT count(*) AS unsettled_wallet_memberships, count(DISTINCT user_id) AS affected_users
FROM kkai_membership_billing WHERE created_at <= :'cutover_epoch'::bigint AND source = 'wallet' AND state = 'reserved';
SELECT count(*) AS unfinished_legacy_mj, count(DISTINCT user_id) AS affected_users
FROM midjourneys m WHERE quota > 0 AND COALESCE(progress, '') <> '100%'
  AND NOT EXISTS (SELECT 1 FROM kkai_membership_billing b WHERE b.user_id = m.user_id
                  AND b.request_id = 'mj:' || m.id::text AND b.billing_scope = 'midjourney');

SELECT count(*) AS verified_pending, count(*) FILTER (WHERE top_up_id IS NULL) AS unassigned
FROM wallet_payment_receipts WHERE verification_status = 'verified' AND processing_status <> 'credited';
SELECT topic, status, count(*) AS queued FROM kkai_outbox
WHERE status IN ('pending', 'dead') AND topic IN ('task.billing.recover.v1', 'kkai.billing.topup.completed', 'wallet.refund.v1')
GROUP BY topic, status ORDER BY topic, status;
COMMIT;
