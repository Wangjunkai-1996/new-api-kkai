-- PostgreSQL 16+ with logs in the same database as the membership ledger.
-- psql -X -d newapi -v from_utc=2026-12-07T12:30:00Z -v until_utc=2026-12-07T13:30:00Z \
--   -v channel_id=32 -f scripts/kkai/membership-relay-hold-window.sql
-- Compare one channel and two equally long windows separately. The hold cohort
-- uses creation time and reports current state as of the transaction snapshot.
-- Channel log events and distinct observed requests use the log timestamp.
-- A channel log row is not guaranteed to exist for every upstream attempt.
\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL statement_timeout = '15s';
SET LOCAL lock_timeout = '1s';
SET LOCAL idle_in_transaction_session_timeout = '20s';
SET LOCAL TIME ZONE 'UTC';

SELECT coalesce(
    :'from_utc' ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$'
    AND :'until_utc' ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$'
    AND :'channel_id'::integer > 0
    AND :'until_utc'::timestamptz - :'from_utc'::timestamptz BETWEEN interval '1 minute' AND interval '6 hours'
    AND :'until_utc'::timestamptz <= transaction_timestamp(), false) AS valid_window
\gset
\if :valid_window
\else
    \echo 'Expected a positive channel ID and a completed UTC window between 1 minute and 6 hours.'
    SELECT 'invalid_channel_or_window'::integer;
\endif

WITH bounds AS (
    SELECT extract(epoch FROM :'from_utc'::timestamptz)::bigint AS from_ts,
           extract(epoch FROM :'until_utc'::timestamptz)::bigint AS until_ts,
           floor(extract(epoch FROM transaction_timestamp()))::bigint AS observed_at
), logs_in_window AS MATERIALIZED (
    SELECT l.request_id, l.user_id, l.type, l.model_name, l."group" AS group_key,
           CASE WHEN pg_input_is_valid(l.other, 'jsonb') THEN l.other::jsonb END AS facts
    FROM public.logs l CROSS JOIN bounds p
    WHERE l.channel_id = :'channel_id'::integer AND l.tenant_id = 0
      AND l.created_at >= p.from_ts AND l.created_at < p.until_ts
      AND l.type IN (2, 5, 8)
), events AS MATERIALIZED (
    SELECT request_id, user_id, type, model_name, group_key,
           CASE WHEN facts ->> 'request_path' IN ('/v1/responses', '/v1/responses/compact',
                                                    '/v1/chat/completions', '/v1/messages')
                THEN facts ->> 'request_path' ELSE 'other_or_unknown' END AS route,
           CASE WHEN facts ->> 'status_code' ~ '^[1-5][0-9]{2}$'
                THEN (facts ->> 'status_code')::integer END AS http_status,
           CASE WHEN facts ->> 'error_code' IN ('unknown_error', 'server_error', 'first_output_timeout',
                                                'upstream_stream_read_error', 'bad_response')
                THEN facts ->> 'error_code' END AS error_code,
           CASE WHEN facts #>> '{admin_info,responses_stream_upstream_status_code}' ~ '^[1-5][0-9]{2}$'
                THEN (facts #>> '{admin_info,responses_stream_upstream_status_code}')::integer END AS upstream_status,
           CASE WHEN facts #>> '{admin_info,responses_stream_output_started}' IN ('true', 'false')
                THEN (facts #>> '{admin_info,responses_stream_output_started}')::boolean END AS output_started,
           CASE WHEN facts #>> '{admin_info,responses_stream_failed_event_type}' IN
                     ('response.failed', 'response.incomplete', 'response.error', 'response.cancelled',
                      'response.canceled', 'error', 'stream.decode_error', 'stream.no_successful_terminal')
                THEN facts #>> '{admin_info,responses_stream_failed_event_type}' END AS stream_event
    FROM logs_in_window
), error_evidence AS (
    SELECT request_id, user_id, bool_or(output_started IS TRUE) AS after_output
    FROM events WHERE type = 5 AND request_id <> ''
    GROUP BY request_id, user_id
), ledger_in_window AS MATERIALIZED (
    SELECT b.request_id, b.user_id, b.group_key, b.source, b.state, b.created_at, b.settled_at,
           b.review_started_at, b.review_after, b.dispatched_at, b.review_reason,
           b.reserved_quota, p.observed_at,
           CASE WHEN pg_input_is_valid(b.snapshot, 'jsonb') THEN b.snapshot::jsonb END AS facts
    FROM public.kkai_membership_billing b CROSS JOIN bounds p
    WHERE b.billing_scope = 'relay' AND b.state IN ('reserved','released','settled')
      AND b.created_at >= p.from_ts AND b.created_at < p.until_ts
      AND b.review_channel_id = :'channel_id'::integer
), cohort AS (
    SELECT b.*, e.request_id IS NOT NULL AS matched_error, e.after_output,
           CASE WHEN b.source = 'membership' THEN 'membership'
                WHEN b.source = 'wallet' AND b.facts ->> 'account_id' ~ '^[1-9][0-9]*$'
                    THEN 'member_wallet_fallback'
                WHEN b.source = 'wallet' THEN 'wallet_other_or_unknown'
                ELSE 'unknown' END AS funding,
           CASE WHEN jsonb_typeof(b.facts -> 'quota_per_unit') = 'number'
                THEN nullif(greatest((b.facts ->> 'quota_per_unit')::numeric, 0), 0) END AS units_per_usd
    FROM ledger_in_window b LEFT JOIN error_evidence e USING (request_id, user_id)
), log_summary AS (
    SELECT model_name, group_key, route, type, http_status, error_code, upstream_status, output_started, stream_event,
           count(*) AS log_events,
           count(DISTINCT (user_id,request_id)) FILTER (WHERE request_id <> '') AS distinct_observed_requests,
           count(*) FILTER (WHERE coalesce(request_id, '') = '') AS unlinked_log_events
    FROM events
    GROUP BY GROUPING SETS ((), (model_name, group_key, route, type, http_status, error_code, upstream_status, output_started, stream_event))
), hold_summary AS (
    SELECT facts ->> 'model_name' AS model_name, group_key, funding,
           count(*) AS authorization_requests,
           count(*) FILTER (WHERE matched_error) AS authorizations_with_error_in_window,
           count(*) FILTER (WHERE after_output) AS authorizations_with_error_after_output_in_window,
           count(*) FILTER (WHERE review_started_at > 0) AS review_requests,
           count(*) FILTER (WHERE state = 'reserved') AS open_requests,
           coalesce(sum(reserved_quota::numeric) FILTER (WHERE state = 'reserved'), 0) AS open_quota,
           round(coalesce(sum(reserved_quota / units_per_usd) FILTER (WHERE state = 'reserved'), 0), 6) AS open_usd_known,
           count(*) FILTER (WHERE units_per_usd IS NULL) AS authorizations_without_currency,
           round(coalesce(sum(reserved_quota / units_per_usd) FILTER (WHERE review_started_at > 0), 0), 6) AS review_face_usd_known,
           count(*) FILTER (WHERE state = 'reserved' AND created_at <= observed_at - 7200
                            AND (review_started_at > 0 OR (dispatched_at > 0 AND review_after > 0 AND review_after <= observed_at)))
               AS open_review_candidates_after_two_hours,
           max(observed_at - created_at) FILTER (WHERE state = 'reserved') AS oldest_open_seconds,
           count(*) FILTER (WHERE state = 'released' AND settled_at >= created_at) AS release_timing_count,
           percentile_disc(0.5) WITHIN GROUP (ORDER BY settled_at - created_at)
               FILTER (WHERE state = 'released' AND settled_at >= created_at) AS release_p50_seconds,
           percentile_disc(0.95) WITHIN GROUP (ORDER BY settled_at - created_at)
               FILTER (WHERE state = 'released' AND settled_at >= created_at) AS release_p95_seconds,
           count(*) FILTER (WHERE state = 'released' AND review_reason IN (
               'no_evidence_compensation', 'pilot_early_no_evidence_compensation', 'standard_early_no_evidence_compensation'))
               AS platform_compensation_requests,
           round(coalesce(sum(reserved_quota / units_per_usd) FILTER (WHERE state = 'released' AND review_reason IN (
               'no_evidence_compensation', 'pilot_early_no_evidence_compensation', 'standard_early_no_evidence_compensation')), 0), 6)
               AS platform_compensation_face_usd_known
    FROM cohort GROUP BY GROUPING SETS ((), (facts ->> 'model_name', group_key, funding))
)
SELECT jsonb_build_object(
   'channel_id', :'channel_id'::integer,
   'from_utc', :'from_utc'::timestamptz,
   'until_utc', :'until_utc'::timestamptz,
   'observed_at', transaction_timestamp(),
   'log_rollup', (SELECT jsonb_agg(to_jsonb(s) ORDER BY model_name NULLS FIRST, group_key, route, type, http_status, error_code, upstream_status, output_started, stream_event) FROM log_summary s),
   'ledger_rollup', (SELECT jsonb_agg(to_jsonb(s) ORDER BY model_name NULLS FIRST, group_key, funding) FROM hold_summary s)
) AS channel_hold_window;

ROLLBACK;
