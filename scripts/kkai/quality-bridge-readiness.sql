-- PostgreSQL, before quality-v2 apply. Run as one statement in a bounded
-- READ ONLY transaction after the last v1 writer has drained. A nonzero
-- missing_holds count or an error blocks expansion. No account data leaves
-- the database. This checks in-flight reservations, not deployment identity.
WITH task_holds AS (
    SELECT id, tenant_id, user_id, quota, private_data::json AS pd
    FROM tasks
    WHERE private_data::json ->> 'billing_state' IN ('reserved','dispatching','accepted','ambiguous')
), holds(kind, tenant_id, k, payer, sub_id, token_id, amount, expected_state) AS (
    SELECT 'task', tenant_id, 'task:' || id, user_id,
           COALESCE((pd ->> 'subscription_id')::bigint,0), COALESCE((pd ->> 'token_id')::bigint,0),
           CASE WHEN pd ->> 'billing_source'='subscription' THEN quota ELSE (pd ->> 'token_quota')::bigint END,
           CASE WHEN pd ->> 'billing_source'='subscription' THEN 'reserved' ELSE 'key_hold' END
    FROM task_holds
    WHERE (pd ->> 'billing_source'='subscription' AND quota>0)
       OR (tenant_id=0 AND pd ->> 'billing_source'='wallet' AND (pd ->> 'token_quota')::bigint>0)
    UNION ALL
    SELECT 'image', 0, 'image:' || id, user_id, subscription_id, 0, reserved_quota, 'reserved'
    FROM kkai_image_generations
    WHERE billing_source='subscription' AND billing_state IN ('reserved','processing') AND reserved_quota>0
    UNION ALL
    SELECT 'membership', 0, 'membership:' || request_id, user_id, 0, token_id, token_reserved, 'key_hold'
    FROM kkai_membership_billing
    WHERE state='reserved' AND token_quota_debited AND token_reserved>0
    UNION ALL
    SELECT 'relay', 0, c.business_key, c.user_id, c.account_id, c.token_id, r.pre_consumed, 'relay_hold'
    FROM quality_charges c
    LEFT JOIN subscription_pre_consume_records r ON r.request_id=c.request_id AND r.user_id=c.user_id
        AND r.user_subscription_id=c.account_id AND r.status='consumed'
    WHERE c.tenant_id=0 AND c.state='awaiting_charge' AND c.source='subscription'
      AND c.business_key='relay:' || c.request_id AND c.reserved_quota>0
), receipts AS (
    SELECT DISTINCT ON (input) input, result::json AS f
    FROM quality_operations
    WHERE tenant_id=0 AND actor_id=0 AND action='v2_funding'
    ORDER BY input,operation_key DESC
)
SELECT count(*) AS open_holds, count(*) FILTER (WHERE r.input IS NULL) AS missing_holds,
       (SELECT count(*) FROM quality_operations WHERE tenant_id=0 AND actor_id=0
        AND action IN ('v2_dispatch','v2_funding')) AS pending_receipts,
       (SELECT count(*)=1 AND bool_and(paused) FROM quality_settings WHERE tenant_id=0) AS paused
FROM holds h
LEFT JOIN receipts r ON r.input=h.k AND r.f ->> 'BusinessKey'=h.k
    AND (r.f ->> 'TenantID')::bigint=h.tenant_id AND (r.f ->> 'UserID')::bigint=h.payer
    AND (r.f ->> 'SubscriptionID')::bigint=h.sub_id AND (r.f ->> 'TokenID')::bigint=h.token_id
    AND (r.f ->> 'Quota')::bigint=h.amount AND r.f ->> 'State'=h.expected_state;
