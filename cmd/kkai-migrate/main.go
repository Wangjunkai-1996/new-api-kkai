package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/kkaischemacli"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/kkaimigrate"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func main() {
	var (
		qualityExpand, qualityProof      string
		qualityExpandV2                  string
		dsn                              string
		dsnFromStdin                     bool
		dryRun                           bool
		checkOnly                        bool
		currentOnly                      bool
		precheck                         bool
		describe                         bool
		dialect                          string
		minimumVersion                   int64
		targetVersion                    int64
		tenantLogSchema                  string
		tenantExpand                     string
		tenantControllerProof            string
		tenantRuntime                    bool
		resellerPrefix                   string
		requestTicket                    string
		invoiceMigration                 string
		invoiceControllerProof           string
		walletPaymentMigration           string
		walletPaymentControllerProof     string
		shopMigration                    string
		shopControllerProof              string
		membershipPaymentMigration       string
		membershipPaymentControllerProof string
		observe                          bool
		jsonOutput                       bool
		timeout                          time.Duration

		membershipBillingRecoveryMigration       string
		membershipBillingRecoveryControllerProof string
		rc49Expand                               string
		rc49ControllerProof                      string
		skydiveExpand, skydiveProof              string
		academyExpand                            string
		academyProof                             string
		cashoutExpand, cashoutProof              string
		walletRefundExpand                       string
		walletRefundProof                        string
		videoWebhookExpand                       string
		videoWebhookControllerProof              string
		videoMediaMetadataExpand                 string
		videoMediaMetadataControllerProof        string
	)
	flag.StringVar(&dsn, "dsn", firstNonEmpty(os.Getenv("KKAI_MIGRATION_DSN"), os.Getenv("SQL_DSN")), "database DSN")
	flag.BoolVar(&dsnFromStdin, "dsn-stdin", false, "read one database DSN from stdin")
	flag.BoolVar(&dryRun, "dry-run", false, "show pending migrations without applying them")
	flag.BoolVar(&checkOnly, "check", false, "verify the minimum schema version and exit")
	flag.BoolVar(&currentOnly, "current", false, "observe the current database migration prefix")
	flag.BoolVar(&precheck, "precheck", false, "run the read-only precheck for an explicit maintenance target")
	flag.BoolVar(&describe, "describe-contract", false, "describe the runtime schema contract")
	flag.StringVar(&dialect, "dialect", "", "database dialect for --describe-contract")
	flag.Int64Var(&minimumVersion, "min-version", 0, "minimum schema version for --check; defaults to the dialect requirement")
	flag.Int64Var(&targetVersion, "target", 0, "explicit target: 3 (new database baseline), 4, 5, 6, 7, 8, 9, 10, 11, or 13; 15/16/17/18/19/20/21 permit precheck/dry-run only; target 12 is retired; omitted keeps the runtime target")
	flag.BoolVar(&observe, "observe", false, "read and validate the current database migration prefix")
	flag.BoolVar(&jsonOutput, "json", false, "emit machine-readable JSON")
	flag.DurationVar(&timeout, "timeout", 5*time.Minute, "overall migration timeout")
	flag.StringVar(&tenantLogSchema, "tenant-log-schema", "", "separate LOG_DB tenant schema operation: apply, check, or status")
	flag.StringVar(&tenantExpand, "tenant-expand", "", "online expansion: plan/status/check are read-only; apply/finalize require the installed root-controller proof")
	flag.StringVar(&tenantControllerProof, "tenant-controller-proof", "", "fixed root-controller proof mount for apply/finalize")
	flag.BoolVar(&tenantRuntime, "tenant-runtime", false, "declare compiled tenant runtime capability; requires --dialect and --json, no database access")
	flag.StringVar(&resellerPrefix, "reseller-prefix", "", "independent v15 prefix operation: plan/status are read-only; apply requires the installed root-controller proof")
	flag.StringVar(&requestTicket, "request-ticket", "", "independent v16 request ticket operation: plan/status are read-only; apply requires the installed root-controller proof")
	flag.StringVar(&invoiceMigration, "invoice-migration", "", "independent v17 invoice operation: plan/status are read-only; apply requires the installed invoice-controller proof")
	flag.StringVar(&invoiceControllerProof, "invoice-controller-proof", "", "fixed root invoice-controller proof mount for invoice apply")
	flag.StringVar(&walletPaymentMigration, "wallet-payment-migration", "", "independent v18 wallet payment operation: plan/status are read-only; apply requires the installed wallet payment controller proof")
	flag.StringVar(&walletPaymentControllerProof, "wallet-payment-controller-proof", "", "fixed root wallet payment controller proof mount for wallet payment apply")
	flag.StringVar(&shopMigration, "shop-migration", "", "independent v19 shop operation: plan/status are read-only; apply requires the installed shop controller proof")
	flag.StringVar(&shopControllerProof, "shop-controller-proof", "", "fixed root shop controller proof mount for shop apply")
	flag.StringVar(&membershipPaymentMigration, "membership-payment-migration", "", "independent v20 membership payment operation: plan/status are read-only; apply requires the installed membership payment controller proof")
	flag.StringVar(&membershipPaymentControllerProof, "membership-payment-controller-proof", "", "fixed root membership payment controller proof mount for membership payment apply")
	flag.StringVar(&membershipBillingRecoveryMigration, "membership-billing-recovery-migration", "", "independent v21 billing recovery operation: plan/status are read-only; apply requires the installed billing recovery controller proof")
	flag.StringVar(&membershipBillingRecoveryControllerProof, "membership-billing-recovery-controller-proof", "", "fixed root billing recovery controller proof mount for billing recovery apply")
	flag.StringVar(&rc49Expand, "rc49-expand", "", "canonical21-preserving rc49 expansion: plan/status, or root-proof apply/repair-index")
	flag.StringVar(&rc49ControllerProof, "rc49-controller-proof", "", "fixed root rc49 controller proof mount for apply or repair-index")
	flag.StringVar(&videoMediaMetadataExpand, "video-media-metadata-expand", "", "canonical21-preserving media metadata expansion: plan/status/check, or root-proof apply")
	flag.StringVar(&videoMediaMetadataControllerProof, "video-media-metadata-controller-proof", "", "fixed root media metadata controller proof mount for apply")
	flag.StringVar(&videoWebhookExpand, "video-webhook-expand", "", "optional video webhook schema: plan/check, or root-proof apply")
	flag.StringVar(&videoWebhookControllerProof, "video-webhook-controller-proof", "", "fixed root video webhook controller proof mount for apply")
	flag.StringVar(&skydiveExpand, "skydive-expand", "", "optional skydive schema: plan, check, or root-proof apply")
	flag.StringVar(&skydiveProof, "skydive-controller-proof", "", "fixed skydive proof mount for apply")
	flag.StringVar(&academyExpand, "academy-expand", "", "optional academy schema: plan, check, or root-proof apply")
	flag.StringVar(&academyProof, "academy-controller-proof", "", "fixed academy proof mount for apply")
	flag.StringVar(&cashoutExpand, "invitation-cashout-expand", "", "optional invitation cashout schema: plan, check, or root-proof apply")
	flag.StringVar(&cashoutProof, "invitation-cashout-controller-proof", "", "fixed invitation cashout proof mount for apply")
	flag.StringVar(&walletRefundExpand, "wallet-refund-expand", "", "optional wallet refund schema: plan, check, or root-proof apply")
	flag.StringVar(&walletRefundProof, "wallet-refund-controller-proof", "", "fixed wallet refund proof mount for apply")
	flag.StringVar(&qualityExpand, "quality-expand", "", "optional quality guarantee schema: plan, check, or root-proof apply")
	flag.StringVar(&qualityExpandV2, "quality-expand-v2", "", "quality guarantee funding evidence schema: plan, check, or root-proof apply")
	flag.StringVar(&qualityProof, "quality-controller-proof", "", "root controller proof for quality expansion")
	flag.Parse()
	var v1Requested, v2Requested, proofRequested bool
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "quality-expand":
			v1Requested = true
		case "quality-expand-v2":
			v2Requested = true
		case "quality-controller-proof":
			proofRequested = true
		}
	})
	if v1Requested || v2Requested || proofRequested {
		if v1Requested == v2Requested || qualityExpand == "" && qualityExpandV2 == "" {
			log.Fatal("choose exactly one quality expansion version")
		}
		flag.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "quality-expand", "quality-expand-v2", "quality-controller-proof", "dsn", "dsn-stdin", "timeout", "json":
			default:
				log.Fatalf("--quality-expand cannot be combined with --%s", f.Name)
			}
		})
		if !jsonOutput || flag.NArg() != 0 {
			log.Fatal("--quality-expand requires --json")
		}
		dsn, err := resolveMigrationDSN(dsn, dsnFromStdin, os.Stdin)
		if err != nil {
			log.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		run := runQualityExpansion
		if qualityExpandV2 != "" {
			run, qualityExpand = runQualityV2Expansion, qualityExpandV2
		}
		if err := run(ctx, dsn, qualityExpand, qualityProof, os.Stdout); err != nil {
			log.Fatalf("KKAI quality expansion: %v", err)
		}
		return
	}
	if skydiveExpand != "" || skydiveProof != "" {
		flag.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "skydive-expand", "skydive-controller-proof", "dsn", "dsn-stdin", "timeout", "json":
			default:
				log.Fatalf("--skydive-expand cannot be combined with --%s", f.Name)
			}
		})
		if !jsonOutput || flag.NArg() != 0 {
			log.Fatal("--skydive-expand requires --json")
		}
		dsn, err := resolveMigrationDSN(dsn, dsnFromStdin, os.Stdin)
		if err != nil {
			log.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		if err := runOptionalExpansion(ctx, dsn, skydiveExpand, skydiveProof, os.Stdout, "/run/skydive-expansion/proof.json", kkaimigrate.SkydiveExpansion, "kkai_skydive_expansion_proof_v1", kkaimigrate.PlanSkydiveExpansion, kkaimigrate.SkydivePlanChecksum, kkaimigrate.ApplySkydiveExpansion); err != nil {
			log.Fatalf("KKAI skydive expansion: %v", err)
		}
		return
	}
	if academyExpand != "" || academyProof != "" {
		flag.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "academy-expand", "academy-controller-proof", "dsn", "dsn-stdin", "timeout", "json":
			default:
				log.Fatalf("--academy-expand cannot be combined with --%s", f.Name)
			}
		})
		if !jsonOutput || flag.NArg() != 0 {
			log.Fatal("--academy-expand requires --json")
		}
		dsn, err := resolveMigrationDSN(dsn, dsnFromStdin, os.Stdin)
		if err != nil {
			log.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		if err := runOptionalExpansion(ctx, dsn, academyExpand, academyProof, os.Stdout, "/run/academy-expansion/proof.json", kkaimigrate.AcademyExpansion, "kkai_academy_expansion_proof_v1", kkaimigrate.PlanAcademyExpansion, kkaimigrate.AcademyPlanChecksum, kkaimigrate.ApplyAcademyExpansion); err != nil {
			log.Fatalf("KKAI academy expansion: %v", err)
		}
		return
	}
	if cashoutExpand != "" || cashoutProof != "" {
		flag.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "invitation-cashout-expand", "invitation-cashout-controller-proof", "dsn", "dsn-stdin", "timeout", "json":
			default:
				log.Fatalf("--invitation-cashout-expand cannot be combined with --%s", f.Name)
			}
		})
		if !jsonOutput || flag.NArg() != 0 {
			log.Fatal("--invitation-cashout-expand requires --json")
		}
		dsn, err := resolveMigrationDSN(dsn, dsnFromStdin, os.Stdin)
		if err != nil {
			log.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		if err := runCashoutExpansion(ctx, dsn, cashoutExpand, cashoutProof, os.Stdout); err != nil {
			log.Fatalf("KKAI invitation cashout expansion: %v", err)
		}
		return
	}
	if walletRefundExpand != "" || walletRefundProof != "" {
		flag.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "wallet-refund-expand", "wallet-refund-controller-proof", "dsn", "dsn-stdin", "timeout", "json":
			default:
				log.Fatalf("--wallet-refund-expand cannot be combined with --%s", f.Name)
			}
		})
		if !jsonOutput || flag.NArg() != 0 {
			log.Fatal("--wallet-refund-expand requires --json")
		}
		dsn, err := resolveMigrationDSN(dsn, dsnFromStdin, os.Stdin)
		if err != nil {
			log.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		if err := runOptionalExpansion(ctx, dsn, walletRefundExpand, walletRefundProof, os.Stdout, "/run/wallet-refund-expansion/proof.json", kkaimigrate.WalletRefundExpansion, "kkai_wallet_refund_expansion_proof_v1", kkaimigrate.PlanWalletRefundExpansion, kkaimigrate.WalletRefundPlanChecksum, kkaimigrate.ApplyWalletRefundExpansion); err != nil {
			log.Fatalf("KKAI wallet refund expansion: %v", err)
		}
		return
	}
	if videoWebhookExpand != "" || videoWebhookControllerProof != "" {
		flag.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "video-webhook-expand", "video-webhook-controller-proof", "dsn", "dsn-stdin", "timeout", "json":
			default:
				log.Fatalf("--video-webhook-expand cannot be combined with --%s", f.Name)
			}
		})
		if !jsonOutput || flag.NArg() != 0 {
			log.Fatal("--video-webhook-expand requires --json")
		}
		dsn, err := resolveMigrationDSN(dsn, dsnFromStdin, os.Stdin)
		if err != nil {
			log.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		if err := runVideoWebhookExpansion(ctx, dsn, videoWebhookExpand, videoWebhookControllerProof, os.Stdout); err != nil {
			log.Fatalf("KKAI video webhook expansion: %v", err)
		}
		return
	}

	if videoMediaMetadataControllerProof != "" && videoMediaMetadataExpand != "apply" {
		log.Fatal("--video-media-metadata-controller-proof is only valid for --video-media-metadata-expand apply")
	}
	if videoMediaMetadataExpand != "" {
		if err := validateVideoMediaMetadataCommand(videoMediaMetadataExpand, videoMediaMetadataControllerProof, jsonOutput, tenantRuntime || describe || observe || precheck || currentOnly || checkOnly || dryRun || minimumVersion != 0 || targetVersion != 0 || dialect != "" || tenantLogSchema != "" || tenantExpand != "" || resellerPrefix != "" || requestTicket != "" || invoiceMigration != "" || invoiceControllerProof != "" || walletPaymentMigration != "" || walletPaymentControllerProof != "" || shopMigration != "" || shopControllerProof != "" || membershipPaymentMigration != "" || membershipPaymentControllerProof != "" || membershipBillingRecoveryMigration != "" || membershipBillingRecoveryControllerProof != "" || tenantControllerProof != "" || rc49Expand != "" || rc49ControllerProof != "" || flag.NArg() != 0); err != nil {
			log.Fatal(err)
		}
	}
	if rc49ControllerProof != "" && rc49Expand != "apply" && rc49Expand != "repair-index" {
		log.Fatal("--rc49-controller-proof is only valid for --rc49-expand apply or repair-index")
	}
	if rc49Expand != "" {
		if err := validateRC49OnlineCommand(rc49Expand, rc49ControllerProof, jsonOutput, tenantRuntime || describe || observe || precheck || currentOnly || checkOnly || dryRun || minimumVersion != 0 || targetVersion != 0 || dialect != "" || tenantLogSchema != "" || tenantExpand != "" || resellerPrefix != "" || requestTicket != "" || invoiceMigration != "" || invoiceControllerProof != "" || walletPaymentMigration != "" || walletPaymentControllerProof != "" || shopMigration != "" || shopControllerProof != "" || membershipPaymentMigration != "" || membershipPaymentControllerProof != "" || membershipBillingRecoveryMigration != "" || membershipBillingRecoveryControllerProof != "" || tenantControllerProof != "" || flag.NArg() != 0); err != nil {
			log.Fatal(err)
		}
	}
	if membershipBillingRecoveryControllerProof != "" && membershipBillingRecoveryMigration != "apply" {
		log.Fatal("--membership-billing-recovery-controller-proof is only valid for --membership-billing-recovery-migration apply")
	}
	if membershipBillingRecoveryMigration != "" {
		if err := validateMembershipBillingRecoveryMigrationCommand(membershipBillingRecoveryMigration, membershipBillingRecoveryControllerProof, jsonOutput, tenantRuntime || describe || observe || precheck || currentOnly || checkOnly || dryRun || minimumVersion != 0 || targetVersion != 0 || dialect != "" || tenantLogSchema != "" || tenantExpand != "" || resellerPrefix != "" || requestTicket != "" || invoiceMigration != "" || invoiceControllerProof != "" || walletPaymentMigration != "" || walletPaymentControllerProof != "" || shopMigration != "" || shopControllerProof != "" || membershipPaymentMigration != "" || membershipPaymentControllerProof != "" || tenantControllerProof != "" || flag.NArg() != 0); err != nil {
			log.Fatal(err)
		}
	}
	if tenantRuntime {
		if !jsonOutput || dialect == "" || membershipPaymentMigration != "" || membershipPaymentControllerProof != "" || tenantExpand != "" || resellerPrefix != "" || requestTicket != "" || invoiceMigration != "" || invoiceControllerProof != "" || walletPaymentMigration != "" || walletPaymentControllerProof != "" || shopMigration != "" || shopControllerProof != "" || tenantControllerProof != "" || describe || observe || precheck || currentOnly || checkOnly || dryRun || minimumVersion != 0 || targetVersion != 0 || tenantLogSchema != "" || dsnFromStdin || flag.NArg() != 0 {
			log.Fatal("--tenant-runtime requires only --dialect and --json")
		}
		if err := writeTenantRuntimeContract(dialect, os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if tenantControllerProof != "" && tenantExpand != "apply" && tenantExpand != "finalize" && resellerPrefix != "apply" && requestTicket != "apply" {
		log.Fatal("--tenant-controller-proof is only valid for a controlled apply/finalize operation")
	}
	if invoiceControllerProof != "" && invoiceMigration != "apply" {
		log.Fatal("--invoice-controller-proof is only valid for --invoice-migration apply")
	}
	if walletPaymentControllerProof != "" && walletPaymentMigration != "apply" {
		log.Fatal("--wallet-payment-controller-proof is only valid for --wallet-payment-migration apply")
	}
	if membershipPaymentControllerProof != "" && membershipPaymentMigration != "apply" {
		log.Fatal("--membership-payment-controller-proof is only valid for --membership-payment-migration apply")
	}
	if membershipPaymentMigration != "" {
		if err := validateMembershipPaymentMigrationCommand(membershipPaymentMigration, membershipPaymentControllerProof, jsonOutput, describe || observe || precheck || currentOnly || checkOnly || dryRun || minimumVersion != 0 || targetVersion != 0 || dialect != "" || tenantLogSchema != "" || tenantExpand != "" || resellerPrefix != "" || requestTicket != "" || invoiceMigration != "" || invoiceControllerProof != "" || walletPaymentMigration != "" || walletPaymentControllerProof != "" || shopMigration != "" || shopControllerProof != "" || tenantControllerProof != "" || flag.NArg() != 0); err != nil {
			log.Fatal(err)
		}
	}
	if shopControllerProof != "" && shopMigration != "apply" {
		log.Fatal("--shop-controller-proof is only valid for --shop-migration apply")
	}
	if shopMigration != "" {
		if err := validateShopMigrationCommand(shopMigration, shopControllerProof, jsonOutput, describe || observe || precheck || currentOnly || checkOnly || dryRun || minimumVersion != 0 || targetVersion != 0 || dialect != "" || tenantLogSchema != "" || tenantExpand != "" || resellerPrefix != "" || requestTicket != "" || invoiceMigration != "" || invoiceControllerProof != "" || walletPaymentMigration != "" || walletPaymentControllerProof != "" || tenantControllerProof != "" || flag.NArg() != 0); err != nil {
			log.Fatal(err)
		}
	}
	if invoiceMigration != "" {
		if err := validateInvoiceMigrationCommand(invoiceMigration, invoiceControllerProof, jsonOutput, describe || observe || precheck || currentOnly || checkOnly || dryRun || minimumVersion != 0 || targetVersion != 0 || dialect != "" || tenantLogSchema != "" || tenantExpand != "" || resellerPrefix != "" || requestTicket != "" || walletPaymentMigration != "" || walletPaymentControllerProof != "" || shopMigration != "" || shopControllerProof != "" || tenantControllerProof != "" || flag.NArg() != 0); err != nil {
			log.Fatal(err)
		}
	}
	if walletPaymentMigration != "" {
		if err := validateWalletPaymentMigrationCommand(walletPaymentMigration, walletPaymentControllerProof, jsonOutput, shopMigration != "" || shopControllerProof != "" || describe || observe || precheck || currentOnly || checkOnly || dryRun || minimumVersion != 0 || targetVersion != 0 || dialect != "" || tenantLogSchema != "" || tenantExpand != "" || resellerPrefix != "" || requestTicket != "" || invoiceMigration != "" || invoiceControllerProof != "" || tenantControllerProof != "" || flag.NArg() != 0); err != nil {
			log.Fatal(err)
		}
	}
	if requestTicket != "" {
		if err := validateRequestTicketCommand(requestTicket, tenantControllerProof, jsonOutput, describe || observe || precheck || currentOnly || checkOnly || dryRun || minimumVersion != 0 || targetVersion != 0 || dialect != "" || tenantLogSchema != "" || tenantExpand != "" || resellerPrefix != "" || invoiceMigration != "" || invoiceControllerProof != "" || walletPaymentMigration != "" || walletPaymentControllerProof != "" || shopMigration != "" || shopControllerProof != "" || flag.NArg() != 0); err != nil {
			log.Fatal(err)
		}
	}
	if resellerPrefix != "" {
		if err := validateResellerPrefixCommand(resellerPrefix, tenantControllerProof, jsonOutput, describe || observe || precheck || currentOnly || checkOnly || dryRun || minimumVersion != 0 || targetVersion != 0 || dialect != "" || tenantLogSchema != "" || tenantExpand != "" || requestTicket != "" || invoiceMigration != "" || invoiceControllerProof != "" || walletPaymentMigration != "" || walletPaymentControllerProof != "" || shopMigration != "" || shopControllerProof != "" || flag.NArg() != 0); err != nil {
			log.Fatal(err)
		}
	}
	if tenantExpand != "" {
		if err := validateTenantOnlineCommand(tenantExpand, tenantControllerProof, jsonOutput, describe || observe || precheck || currentOnly || checkOnly || dryRun || minimumVersion != 0 || targetVersion != 0 || dialect != "" || tenantLogSchema != "" || resellerPrefix != "" || requestTicket != "" || invoiceMigration != "" || invoiceControllerProof != "" || walletPaymentMigration != "" || walletPaymentControllerProof != "" || shopMigration != "" || shopControllerProof != "" || flag.NArg() != 0); err != nil {
			log.Fatal(err)
		}
	}
	if tenantLogSchema != "" {
		if tenantLogSchema != "apply" && tenantLogSchema != "check" && tenantLogSchema != "status" {
			log.Fatal("--tenant-log-schema expects apply, check, or status")
		}
		if describe || observe || precheck || currentOnly || checkOnly || dryRun || minimumVersion != 0 || targetVersion != 0 || dialect != "" || jsonOutput {
			log.Fatal("--tenant-log-schema cannot be combined with other operations")
		}
	}
	if describe {
		if strings.TrimSpace(dialect) == "" || !jsonOutput || observe || checkOnly || dryRun || currentOnly || precheck || minimumVersion != 0 || targetVersion != 0 || dsnFromStdin {
			log.Fatal("--describe-contract requires --dialect and --json and cannot be combined with database operations")
		}
		output, err := describeContractJSON(dialect)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(output)
		return
	}
	if precheck {
		if !jsonOutput || (targetVersion != kkaimigrate.AuthenticationSchemaVersion && targetVersion != kkaimigrate.TenantSchemaVersion && targetVersion != kkaimigrate.TenantCompatibilitySchemaVersion && targetVersion != kkaimigrate.ResellerApplicationSchemaVersion && targetVersion != kkaimigrate.RequestTicketSchemaVersion && targetVersion != kkaimigrate.InvoiceSchemaVersion && targetVersion != kkaimigrate.WalletPaymentSchemaVersion && targetVersion != kkaimigrate.ShopSchemaVersion && targetVersion != kkaimigrate.MembershipPaymentSchemaVersion && targetVersion != kkaimigrate.MembershipBillingRecoverySchemaVersion) || observe || currentOnly || checkOnly || dryRun || minimumVersion != 0 || dialect != "" {
			log.Fatal("--precheck requires --target 8, 12, 13, 15, 16, 17, 18, 19, 20, or 21 and --json and cannot be combined with other operations")
		}
	} else if observe {
		if !currentOnly || !jsonOutput || checkOnly || dryRun || minimumVersion != 0 || targetVersion != 0 || dialect != "" {
			log.Fatal("--observe requires --current --json and cannot be combined with migration operations")
		}
	} else if currentOnly || jsonOutput && tenantExpand == "" && resellerPrefix == "" && requestTicket == "" && invoiceMigration == "" && walletPaymentMigration == "" && shopMigration == "" && membershipPaymentMigration == "" && membershipBillingRecoveryMigration == "" && rc49Expand == "" && videoMediaMetadataExpand == "" || dialect != "" {
		log.Fatal("--current and --json require --observe or --describe-contract")
	}

	resolvedDSN, err := resolveMigrationDSN(dsn, dsnFromStdin, os.Stdin)
	if err != nil {
		log.Fatal(err)
	}
	db, err := openDatabase(resolvedDSN)
	if err != nil {
		log.Fatal("failed to open migration database")
	}
	if jsonOutput {
		// SQL diagnostics must not corrupt the machine-readable stdout stream.
		// Operation errors still propagate to the fatal stderr message below.
		db = db.Session(&gorm.Session{Logger: db.Logger.LogMode(logger.Silent)})
	}
	sqlDB, err := db.DB()
	if err != nil {
		log.Fatal("failed to access migration database")
	}
	defer sqlDB.Close()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if videoMediaMetadataExpand != "" {
		if err := runVideoMediaMetadataExpansion(ctx, db, videoMediaMetadataExpand, videoMediaMetadataControllerProof, os.Stdout); err != nil {
			log.Fatalf("KKAI video media metadata expansion failed: %v", err)
		}
		return
	}
	if rc49Expand != "" {
		if err := runRC49Online(ctx, db, rc49Expand, rc49ControllerProof, os.Stdout); err != nil {
			log.Fatalf("KKAI rc49 expansion operation failed: %v", err)
		}
		return
	}
	if membershipBillingRecoveryMigration != "" {
		if err := runMembershipBillingRecoveryMigration(ctx, db, membershipBillingRecoveryMigration, membershipBillingRecoveryControllerProof, os.Stdout); err != nil {
			log.Fatalf("KKAI membership billing recovery migration operation failed: %v", err)
		}
		return
	}
	if membershipPaymentMigration != "" {
		if err := runMembershipPaymentMigration(ctx, db, membershipPaymentMigration, membershipPaymentControllerProof, os.Stdout); err != nil {
			log.Fatalf("KKAI membership payment migration operation failed: %v", err)
		}
		return
	}
	if shopMigration != "" {
		if err := runShopMigration(ctx, db, shopMigration, shopControllerProof, os.Stdout); err != nil {
			log.Fatalf("KKAI shop migration operation failed: %v", err)
		}
		return
	}
	if invoiceMigration != "" {
		if err := runInvoiceMigration(ctx, db, invoiceMigration, invoiceControllerProof, os.Stdout); err != nil {
			log.Fatalf("KKAI invoice migration operation failed: %v", err)
		}
		return
	}
	if walletPaymentMigration != "" {
		if err := runWalletPaymentMigration(ctx, db, walletPaymentMigration, walletPaymentControllerProof, os.Stdout); err != nil {
			log.Fatalf("KKAI wallet payment migration operation failed: %v", err)
		}
		return
	}
	if requestTicket != "" {
		if err := runRequestTicket(ctx, db, requestTicket, tenantControllerProof, os.Stdout); err != nil {
			log.Fatalf("KKAI request ticket operation failed: %v", err)
		}
		return
	}
	if resellerPrefix != "" {
		if err := runResellerPrefix(ctx, db, resellerPrefix, tenantControllerProof, os.Stdout); err != nil {
			log.Fatalf("KKAI reseller prefix operation failed: %v", err)
		}
		return
	}
	if tenantExpand != "" {
		var err error
		if tenantExpand == "apply" || tenantExpand == "finalize" {
			err = runTenantControllerMutation(ctx, db, tenantExpand, tenantControllerProof, os.Stdout)
		} else {
			err = runTenantOnlineInspection(ctx, db, tenantExpand, os.Stdout)
		}
		if err != nil {
			log.Fatalf("KKAI tenant expansion inspection failed: %v", err)
		}
		return
	}
	if tenantLogSchema != "" {
		if err := runTenantLogSchema(ctx, db, tenantLogSchema, os.Stdout); err != nil {
			log.Fatalf("KKAI tenant log schema failed: %v", err)
		}
		return
	}
	if precheck {
		if err := runMigrationPrecheck(ctx, db, targetVersion, os.Stdout); err != nil {
			log.Fatalf("KKAI migration precheck failed: %v", err)
		}
		return
	}
	if observe {
		observation, err := observeCurrentSchema(ctx, db)
		if err != nil {
			log.Fatalf("KKAI schema observation failed: %v", err)
		}
		encoded, err := common.Marshal(observation)
		if err != nil {
			log.Fatal("failed to encode KKAI schema observation")
		}
		fmt.Println(string(encoded))
		return
	}
	if checkOnly {
		if targetVersion != 0 {
			log.Fatal("--check cannot be combined with --target")
		}
		if minimumVersion == 0 {
			err = kkaimigrate.CheckRequired(ctx, db)
		} else {
			err = kkaimigrate.Check(ctx, db, minimumVersion)
		}
		if err != nil {
			log.Fatalf("KKAI schema check failed: %v", err)
		}
		fmt.Println("KKAI schema is ready")
		return
	}

	result, err := applyMigrationTarget(ctx, db, targetVersion, kkaimigrate.Options{DryRun: dryRun})
	if err != nil {
		log.Fatalf("KKAI migration failed: %v", err)
	}
	if dryRun {
		for _, item := range result.Pending {
			fmt.Printf("pending %04d %s %s\n", item.Version, item.Name, item.Checksum)
		}
		return
	}
	for _, item := range result.Applied {
		fmt.Printf("applied %04d %s %s\n", item.Version, item.Name, item.Checksum)
	}
}

func runMigrationPrecheck(ctx context.Context, db *gorm.DB, target int64, output io.Writer) error {
	var result any
	var err error
	var unsafeTenant bool
	switch target {
	case kkaimigrate.AuthenticationSchemaVersion:
		result, err = kkaimigrate.PrecheckAuthenticationExpand(ctx, db)
	case kkaimigrate.TenantSchemaVersion:
		var report *kkaimigrate.TenantSchemaPrecheck
		report, err = kkaimigrate.PrecheckTenantSchema(ctx, db)
		result = report
		unsafeTenant = report != nil && !report.Safe
	case kkaimigrate.TenantCompatibilitySchemaVersion:
		var report *kkaimigrate.TenantCompatibilityPrecheck
		report, err = kkaimigrate.PrecheckTenantCompatibilitySchema(ctx, db)
		result = report
		unsafeTenant = report != nil && !report.Safe
	case kkaimigrate.ResellerApplicationSchemaVersion:
		result, err = kkaimigrate.PrecheckResellerApplicationExpand(ctx, db)
	case kkaimigrate.RequestTicketSchemaVersion:
		result, err = kkaimigrate.PrecheckRequestTicketExpand(ctx, db)
	case kkaimigrate.InvoiceSchemaVersion:
		result, err = kkaimigrate.PrecheckInvoiceExpand(ctx, db)
	case kkaimigrate.MembershipPaymentSchemaVersion:
		result, err = kkaimigrate.PrecheckMembershipPaymentExpand(ctx, db)
	case kkaimigrate.MembershipBillingRecoverySchemaVersion:
		result, err = kkaimigrate.PrecheckMembershipBillingRecoveryExpand(ctx, db)
	case kkaimigrate.ShopSchemaVersion:
		result, err = kkaimigrate.PrecheckShopExpand(ctx, db)
	case kkaimigrate.WalletPaymentSchemaVersion:
		result, err = kkaimigrate.PrecheckWalletPaymentExpand(ctx, db)
	default:
		return fmt.Errorf("unsupported precheck target %d; expected 8, 12, 13, 15, 16, 17, 18, 19, 20, or 21", target)
	}
	if err != nil {
		return err
	}
	encoded, err := common.Marshal(result)
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintln(output, string(encoded)); err != nil {
		return err
	}
	if unsafeTenant {
		return fmt.Errorf("%w: tenant identities are invalid or ambiguous; operator repair required", kkaimigrate.ErrSchemaNotReady)
	}
	return nil
}

func applyMigrationTarget(ctx context.Context, db *gorm.DB, targetVersion int64, options kkaimigrate.Options) (*kkaimigrate.Result, error) {
	switch targetVersion {
	case 0:
		return kkaimigrate.Apply(ctx, db, options)
	case kkaimigrate.JobLeaseSchemaVersion:
		return kkaimigrate.ApplyLegacyBaseline(ctx, db, options)
	case kkaimigrate.OutboxEventKeySchemaVersion:
		return kkaimigrate.ApplyOutboxEventKeyCompatibility(ctx, db, options)
	case kkaimigrate.VideoStudioSchemaVersion:
		return kkaimigrate.ApplyVideoStudioExpand(ctx, db, options)
	case kkaimigrate.VideoSampleCategorySchemaVersion:
		return kkaimigrate.ApplyVideoSampleCategoryExpand(ctx, db, options)
	case kkaimigrate.ImageStudioSchemaVersion:
		return kkaimigrate.ApplyImageStudioExpand(ctx, db, options)
	case kkaimigrate.AuthenticationSchemaVersion:
		return kkaimigrate.ApplyAuthenticationExpand(ctx, db, options)
	case kkaimigrate.RC41ArchitectureSchemaVersion:
		return kkaimigrate.ApplyRC41ArchitectureExpand(ctx, db, options)
	case kkaimigrate.ImageAsyncSchemaVersion:
		return kkaimigrate.ApplyImageAsyncExpand(ctx, db, options)
	case kkaimigrate.MembershipSchemaVersion:
		return kkaimigrate.ApplyMembershipExpand(ctx, db, options)
	case kkaimigrate.TenantSchemaVersion:
		return nil, fmt.Errorf("%w: maintenance target 12 is retired; use explicit --target 13 from pristine schema 11", kkaimigrate.ErrUnsafeMigration)
	case kkaimigrate.TenantCompatibilitySchemaVersion:
		return kkaimigrate.ApplyTenantCompatibilitySchema(ctx, db, options)
	case kkaimigrate.TenantOnlineSchemaVersion:
		return nil, fmt.Errorf("%w: online contract requires verified tenant-aware active, rollback and background runtimes; it is not an ordinary --target operation", kkaimigrate.ErrUnsafeMigration)
	case kkaimigrate.ResellerApplicationSchemaVersion:
		if !options.DryRun {
			return nil, fmt.Errorf("%w: target 15 is read-only; use --reseller-prefix apply with the installed controller proof", kkaimigrate.ErrUnsafeMigration)
		}
		return kkaimigrate.ApplyResellerApplicationExpand(ctx, db, options)
	case kkaimigrate.RequestTicketSchemaVersion:
		if !options.DryRun {
			return nil, fmt.Errorf("%w: target 16 is read-only; use --request-ticket apply with the installed controller proof", kkaimigrate.ErrUnsafeMigration)
		}
		return kkaimigrate.ApplyRequestTicketExpand(ctx, db, options)
	case kkaimigrate.InvoiceSchemaVersion:
		if !options.DryRun {
			return nil, fmt.Errorf("%w: target 17 is read-only; use --invoice-migration apply with the installed invoice-controller proof", kkaimigrate.ErrUnsafeMigration)
		}
		return kkaimigrate.ApplyInvoiceExpand(ctx, db, options)
	case kkaimigrate.MembershipPaymentSchemaVersion:
		if !options.DryRun {
			return nil, fmt.Errorf("%w: target 20 is read-only; use the separately authorized installed membership payment migration controller", kkaimigrate.ErrUnsafeMigration)
		}
		return kkaimigrate.ApplyMembershipPaymentExpand(ctx, db, options)
	case kkaimigrate.MembershipBillingRecoverySchemaVersion:
		if !options.DryRun {
			return nil, fmt.Errorf("%w: target 21 is read-only; use --membership-billing-recovery-migration apply with the installed controller proof", kkaimigrate.ErrUnsafeMigration)
		}
		return kkaimigrate.ApplyMembershipBillingRecoveryExpand(ctx, db, options)
	case kkaimigrate.ShopSchemaVersion:
		if !options.DryRun {
			return nil, fmt.Errorf("%w: target 19 is read-only; use the separately authorized installed shop migration controller", kkaimigrate.ErrUnsafeMigration)
		}
		return kkaimigrate.ApplyShopExpand(ctx, db, options)
	case kkaimigrate.WalletPaymentSchemaVersion:
		if !options.DryRun {
			return nil, fmt.Errorf("%w: target 18 is read-only; wallet expansion requires a separately authorized installed controller", kkaimigrate.ErrUnsafeMigration)
		}
		return kkaimigrate.ApplyWalletPaymentExpand(ctx, db, options)
	default:
		return nil, fmt.Errorf("unsupported KKAI migration target %d; expected 3, 4, 5, 6, 7, 8, 9, 10, 11, 13, or read-only 15/16/17/18/19/20/21", targetVersion)
	}
}

func observeCurrentSchema(ctx context.Context, db *gorm.DB) (*kkaimigrate.Observation, error) {
	observation, err := kkaimigrate.Observe(ctx, db)
	if err != nil {
		return nil, err
	}
	// Observe validates the historical schema at its recorded version. The
	// current application models apply only after its runtime schema is present.
	if observation.CurrentVersion >= kkaimigrate.RequiredRuntimeVersion {
		if err := model.ValidateMainSchemaPrerequisites(db.WithContext(ctx)); err != nil {
			return nil, err
		}
	}
	return observation, nil
}

func describeContractJSON(dialect string) (string, error) {
	contract, err := kkaimigrate.ContractForDialect(strings.TrimSpace(dialect))
	if err != nil {
		return "", err
	}
	output := struct {
		kkaimigrate.SchemaContract
		SchemaManagement string `json:"schema_management"`
	}{
		SchemaContract:   contract,
		SchemaManagement: common.SchemaManagementMode,
	}
	encoded, err := common.Marshal(output)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func resolveMigrationDSN(explicitDSN string, fromStdin bool, reader io.Reader) (string, error) {
	return kkaischemacli.ResolveDSN(
		explicitDSN,
		fromStdin,
		reader,
		"KKAI_MIGRATION_DSN, SQL_DSN, --dsn, or --dsn-stdin is required",
	)
}

func openDatabase(dsn string) (*gorm.DB, error) {
	return kkaischemacli.OpenDatabase(dsn)
}

func firstNonEmpty(values ...string) string {
	return kkaischemacli.FirstNonEmpty(values...)
}

func runTenantLogSchema(ctx context.Context, db *gorm.DB, operation string, output io.Writer) error {
	switch operation {
	case "apply":
		if err := kkaimigrate.ApplyTenantLogSchema(ctx, db, kkaimigrate.Options{}); err != nil {
			return err
		}
	case "check":
		if err := kkaimigrate.CheckTenantLogSchema(ctx, db); err != nil {
			return err
		}
	case "status":
		err := kkaimigrate.CheckTenantLogSchema(ctx, db)
		result := struct {
			Schema string `json:"schema"`
			Ready  bool   `json:"ready"`
		}{"kkai-tenant-log-v12", err == nil}
		encoded, encodeErr := common.Marshal(result)
		if encodeErr != nil {
			return encodeErr
		}
		_, writeErr := fmt.Fprintln(output, string(encoded))
		return writeErr
	default:
		return fmt.Errorf("unsupported tenant log schema operation %q", operation)
	}
	_, err := fmt.Fprintln(output, "KKAI tenant log schema is ready")
	return err
}
