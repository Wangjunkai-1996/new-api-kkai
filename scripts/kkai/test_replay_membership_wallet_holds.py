import io
import runpy
import unittest
from pathlib import Path


SCRIPT = runpy.run_path(str(Path(__file__).with_name("replay-membership-wallet-holds.py")))
HEADER = ",".join(SCRIPT["COLUMNS"])


class WalletHoldReplayTest(unittest.TestCase):
    def replay(self, rows, start=0, as_of=7200):
        reservations = SCRIPT["read_reservations"](io.StringIO(HEADER + "\n" + "\n".join(rows)), as_of)
        return SCRIPT["replay"](reservations, start, as_of)

    def test_concurrent_failure_burst_is_limited_by_member_budget(self):
        quotes = [420_000] * 47 + [495_000] * 53 + [530_000]
        result = self.replay([f"req-{i},member,0,7200,500000,{quote},,eligible,compensated"
                              for i, quote in enumerate(quotes)])

        self.assertEqual(result["eligible_requests"], 101)
        self.assertEqual(result["reduced_requests"], 16)
        self.assertEqual(result["full_hold_budget_fallbacks"], 85)
        self.assertEqual(result["baseline_peak_member_held_usd"], 93.01)
        self.assertEqual(result["pilot_peak_member_held_usd"], 83.57)
        self.assertEqual(result["realized_additional_shortfall_usd"], 0)
        self.assertEqual(result["duration_seconds"]["compensated"]["p95"], 7200)

    def test_global_budget_counts_open_exposure_from_all_members(self):
        result = self.replay([f"req-{i},member-{i},1,,500000,1000000,,eligible,open"
                              for i in range(30)], start=100)
        self.assertEqual(result["pending_count"], 30)
        self.assertEqual(result["peak_global_incremental_risk_usd"], 49)
        self.assertEqual(result["pilot_pending_usd"], 11)

    def test_warmup_peak_uncertain_eligibility_and_realized_loss(self):
        result = self.replay([
            "early,member,10,180,500000,1000000,300000,eligible,settled",
            "uncertain,member,60,,500000,500000,,unknown,open",
        ], start=120, as_of=240)
        self.assertEqual(result["admitted_requests"], 0)
        self.assertEqual(result["baseline_peak_member_held_usd"], 3)
        self.assertEqual(result["pilot_peak_member_held_usd"], 1.25)
        self.assertEqual(result["realized_additional_shortfall_usd"], 0.35)
        self.assertEqual(result["pilot_pending_usd"], 1)
        self.assertEqual(result["baseline_held_usd_minutes"], 4)
        self.assertEqual(result["pilot_held_usd_minutes"], 2.25)

    def test_realized_loss_counts_toward_rolling_budget(self):
        rows = [f"req-{i},member,0,1,500000,1000000,1000000,eligible,settled"
                for i in range(5)]
        rows.extend([
            "within,member,2,3,500000,1000000,0,eligible,settled",
            "aged,member,86401,86402,500000,1000000,0,eligible,settled",
        ])
        result = self.replay(rows, as_of=86402)
        self.assertEqual(result["reduced_requests"], 6)
        self.assertEqual(result["full_hold_budget_fallbacks"], 1)
        self.assertEqual(result["realized_additional_shortfall_usd"], 8.75)

    def test_csv_rejects_duplicate_identity_and_incomplete_terminal_data(self):
        record = "same,member,0,7200,500000,500000,0,eligible,settled"
        with self.assertRaisesRegex(ValueError, "CSV line 3"):
            self.replay([record, record])
        with self.assertRaisesRegex(ValueError, "CSV line 2"):
            self.replay(["other,member,0,7200,500000,500000,,eligible,settled"])
