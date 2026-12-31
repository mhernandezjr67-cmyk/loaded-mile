package engine

import "sort"

// Source is the official page behind a rule. Every hold and every fix names at
// least one. When no official page could be found, the source says so and points
// at the matching entry in Unverified, so nobody mistakes a house choice for law.
type Source struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Section string `json:"section"`
	URL     string `json:"url"`
}

// SourcesReadOn is the day the pages below were read.
const SourcesReadOn = Date("2026-12-30")

func cfr(section string) string {
	part, _, _ := cut(section, ".")
	title := "42"
	if part == "162" {
		title = "45"
	}
	return "https://www.ecfr.gov/current/title-" + title + "/section-" + section
}

const (
	urlCh15    = "https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf"
	urlCh1     = "https://www.cms.gov/Regulations-and-Guidance/Guidance/Manuals/Downloads/clm104c01.pdf"
	urlCh10    = "https://www.cms.gov/Regulations-and-Guidance/Guidance/Manuals/Downloads/bp102c10.pdf"
	urlEdits   = "https://www.cms.gov/regulations-and-guidance/guidance/transmittals/2017downloads/r1947otn.pdf"
	urlRSNAT   = "https://www.cms.gov/files/document/mln6805343-repetitive-scheduled-non-emergent-ambulance-transport-prior-authorization-model.pdf"
	urlTMHP    = "https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/2_01_ambulance_services.pdf"
	urlR1003   = "https://www.cms.gov/regulations-and-guidance/guidance/transmittals/downloads/r1003otn.pdf"
	urlAB03106 = "https://www.cms.gov/Regulations-and-Guidance/Guidance/Transmittals/downloads/AB03106.pdf"
	urlTMHP6   = "https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/1_06_claims_filing.pdf"
	urlOA      = "https://assets-global.website-files.com/63167bd0b4cc9f9b0f328964/63ebe14263a8a11f72d10be7_OA_837P_CompanionGuide_20230125.pdf"
)

var sources = map[string]Source{
	"level-definitions":       {Title: "42 CFR 414.605, Definitions", Section: "ALS assessment, ALS intervention, ALS1, ALS2, BLS, emergency response, SCT", URL: cfr("414.605")},
	"level-manual":            {Title: "Medicare Benefit Policy Manual, chapter 10", Section: "30.1.1", URL: urlCh10},
	"necessity":               {Title: "42 CFR 410.40, Coverage of ambulance services", Section: "(e)(1)", URL: cfr("410.40")},
	"transport-only":          {Title: "Medicare Benefit Policy Manual, chapter 10", Section: "10 and 10.2.6", URL: urlCh10},
	"death":                   {Title: "Medicare Claims Processing Manual, chapter 15", Section: "30.2.1 D and 30.2.4 (modifier QL)", URL: urlCh15},
	"modifiers":               {Title: "Medicare Claims Processing Manual, chapter 15", Section: "30 A", URL: urlCh15},
	"multiple-patients":       {Title: "Medicare Claims Processing Manual, chapter 15", Section: "30.1.2 (modifier GM)", URL: urlCh15},
	"mileage":                 {Title: "Medicare Claims Processing Manual, chapter 15", Section: "30.1.2 (mileage)", URL: urlCh15},
	"loaded-mileage":          {Title: "42 CFR 414.605, Definitions", Section: "Loaded mileage", URL: cfr("414.605")},
	"nearest":                 {Title: "Medicare Benefit Policy Manual, chapter 10", Section: "10.3 and 10.3.5", URL: urlCh10},
	"places":                  {Title: "42 CFR 410.40, Coverage of ambulance services", Section: "(f)", URL: cfr("410.40")},
	"pickup-zip":              {Title: "Medicare Claims Processing Manual, chapter 15", Section: "30.1.2 (origin)", URL: urlCh15},
	"diagnosis":               {Title: "Medicare Claims Processing Manual, chapter 15", Section: "30.1.2 (diagnosis code)", URL: urlCh15},
	"snf":                     {Title: "Medicare Claims Processing Manual, chapter 15", Section: "30.2.2", URL: urlCh15},
	"inpatient":               {Title: "Medicare Claims Processing Manual, chapter 15", Section: "30.1.4", URL: urlCh15},
	"pcs-who":                 {Title: "42 CFR 410.40, Coverage of ambulance services", Section: "(a)", URL: cfr("410.40")},
	"pcs-repetitive":          {Title: "42 CFR 410.40, Coverage of ambulance services", Section: "(e)(2)", URL: cfr("410.40")},
	"ma-coverage":             {Title: "42 CFR 422.101, Requirements relating to basic benefits", Section: "(b)(2)", URL: cfr("422.101")},
	"pcs-other":               {Title: "42 CFR 410.40, Coverage of ambulance services", Section: "(e)(3)", URL: cfr("410.40")},
	"pcs-on-claim":            {Title: "42 CFR 410.41, Requirements for ambulance suppliers", Section: "(c)(1)", URL: cfr("410.41")},
	"signature":               {Title: "42 CFR 424.36, Signature requirements", Section: "(a) and (b)", URL: cfr("424.36")},
	"signature-crew":          {Title: "42 CFR 424.36, Signature requirements", Section: "(b)(6)", URL: cfr("424.36")},
	"rsnat":                   {Title: "CMS MLN6805343, Repetitive Scheduled Non-Emergent Ambulance Transport Prior Authorization Model, January 2026", Section: "all", URL: urlRSNAT},
	"form":                    {Title: "NUCC, 1500 Claim Form Reference Instruction Manual, version 12.0, July 2024", Section: "Items 1 to 33", URL: "https://www.nucc.org/images/stories/PDF/1500_claim_form_instruction_manual_2024_07-v12.pdf"},
	"form-medicare":           {Title: "Medicare Claims Processing Manual, chapter 26", Section: "10.2 to 10.4 and 30", URL: "https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c26pdf.pdf"},
	"form-pickup-zip":         {Title: "Medicare Claims Processing Manual, chapter 15", Section: "30.1.2", URL: urlCh15},
	"form-texas":              {Title: "Texas Medicaid Provider Procedures Manual, Section 6: Claims Filing, December 2026", Section: "6.5", URL: urlTMHP6},
	"paper-medicare":          {Title: "Medicare Claims Processing Manual, chapter 24", Section: "90", URL: "https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c24.pdf"},
	"tx-death":                {Title: "Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026", Section: "2.4.13", URL: urlTMHP},
	"tx-file":                 {Title: "Texas Medicaid 837P Companion Guide D00020, January 2025", Section: "7 and 10", URL: "https://www.tmhp.com/sites/default/files/file-library/edi/acute-care-companion-guides/2025/pdf/D00020_837P_Acute_Care_Companion_Guide.pdf"},
	"tx-authorization":        {Title: "1 Tex. Admin. Code 354.1115", Section: "(3)", URL: "https://www.law.cornell.edu/regulations/texas/1-Tex-Admin-Code-SS-354-1115"},
	"tx-handbook":             {Title: "Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026", Section: "2.2 to 2.4", URL: urlTMHP},
	"tx-duplicate":            {Title: "Texas Medicaid Provider Procedures Manual, Section 6: Claims Filing, December 2026", Section: "6.4.2.8.1 (28 lines) and the duplicate claim edit", URL: urlTMHP6},
	"tx-no-transport":         {Title: "Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026", Section: "2.2.6.10 and 2.4.13", URL: urlTMHP},
	"tx-shared":               {Title: "Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026", Section: "2.2.6.1", URL: urlTMHP},
	"tx-nearest":              {Title: "Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026", Section: "2.2.1", URL: urlTMHP},
	"tx-dual":                 {Title: "Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026", Section: "2.4.3", URL: urlTMHP},
	"tx-one-claim":            {Title: "Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026", Section: "2.4.4.2 (reminder)", URL: urlTMHP},
	"va-ambulance":            {Title: "VA, Types of Veteran care", Section: "Ambulance transport", URL: "https://department.va.gov/vha/community-care/types-of-veteran-care/"},
	"va-claims":               {Title: "VA, Veteran care claims", Section: "Before filing your claim", URL: "https://www.va.gov/COMMUNITYCARE/revenue-ops/Veteran-Care-Claims.asp"},
	"va-travel":               {Title: "38 CFR 70.4 and 70.20, Beneficiary travel", Section: "70.4(d) and 70.20(c)", URL: "https://www.ecfr.gov/current/title-38/section-70.20"},
	"va-notice":               {Title: "38 CFR 17.4020, Authorized non-VA care", Section: "(c)", URL: "https://www.ecfr.gov/current/title-38/section-17.4020"},
	"va-emergency":            {Title: "38 CFR 17.1003, Emergency transportation", Section: "(a) to (e)", URL: "https://www.ecfr.gov/current/title-38/section-17.1003"},
	"va-limits":               {Title: "38 CFR 17.1005, Payment limitations", Section: "(a)", URL: "https://www.ecfr.gov/current/title-38/section-17.1005"},
	"va-90-days":              {Title: "38 CFR 17.1004, Filing claims", Section: "(d)", URL: "https://www.ecfr.gov/current/title-38/section-17.1004"},
	"va-two-years":            {Title: "38 CFR 17.126, Timely filing", Section: "(a)", URL: "https://www.ecfr.gov/current/title-38/section-17.126"},
	"va-180-days":             {Title: "38 U.S.C. 1703D, Prompt payment standard", Section: "(b)", URL: "https://www.law.cornell.edu/uscode/text/38/1703D"},
	"va-medicare":             {Title: "42 CFR 411.8, Services paid for by a Government entity", Section: "(a)", URL: "https://www.ecfr.gov/current/title-42/section-411.8"},
	"tricare-last":            {Title: "32 CFR 199.8, Double coverage", Section: "(c)(1) and (d)", URL: "https://www.ecfr.gov/current/title-32/section-199.8"},
	"tricare-deadline":        {Title: "32 CFR 199.7, Claims submission, review, and payment", Section: "(d)", URL: "https://www.ecfr.gov/current/title-32/section-199.7"},
	"tricare-ambulance":       {Title: "32 CFR 199.4, Basic program benefits", Section: "(d)(3)(v)", URL: "https://www.ecfr.gov/current/title-32/section-199.4"},
	"tricare-policy":          {Title: "TRICARE Policy Manual 6010.60-M, chapter 8, section 1.1, change 130", Section: "3.5", URL: "https://manuals.health.mil/pages/DisplayManualHtmlFile/2024-08-02/AsOf/TP15/C8S1_1.html"},
	"tricare-pay":             {Title: "TRICARE Reimbursement Manual 6010.61-M, chapter 1, section 14", Section: "3.2", URL: "https://manuals.health.mil/pages/DisplayManualHtmlFile/2024-05-30/AsOf/tr15/c1s14.html"},
	"tricare-release":         {Title: "TRICARE Reimbursement Manual 6010.61-M, chapter 1, section 14", Section: "3.6.6 and 3.6.7", URL: "https://manuals.health.mil/pages/DisplayManualHtmlFile/2024-05-30/AsOf/tr15/c1s14.html"},
	"mue":                     {Title: "Medicare NCCI Medically Unlikely Edits, practitioner table, first quarter of 2027", Section: "A0425 to A0434", URL: "https://www.cms.gov/medicare/coding-billing/national-correct-coding-initiative-ncci-edits/medicare-ncci-medically-unlikely-edits"},
	"signature-on-file":       {Title: "Medicare Claims Processing Manual, chapter 26", Section: "10.3, item 12", URL: "https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c26pdf.pdf"},
	"joint-response":          {Title: "Medicare Benefit Policy Manual, chapter 10", Section: "10.5 A", URL: urlCh10},
	"ground-to-air":           {Title: "Medicare Benefit Policy Manual, chapter 10", Section: "10.5 B", URL: urlCh10},
	"tx-crossover":            {Title: "Texas Medicaid Provider Procedures Manual, Section 6: Claims Filing, December 2026", Section: "6.12.1 and 6.12.2", URL: urlTMHP6},
	"gy":                      {Title: "CMS Transmittal 1003 (One-Time Notification), Change Request 7489, effective January 1, 2012", Section: "All", URL: urlR1003},
	"not-a-benefit":           {Title: "CMS Program Memorandum AB-03-106, July 2003", Section: "2.d", URL: urlAB03106},
	"plan-claims":             {Title: "Texas Uniform Managed Care Manual, Chapter 2.0, Uniform Managed Care Claims Manual", Section: "XII", URL: "https://www.hhs.texas.gov/sites/default/files/documents/laws-regulations/handbooks/umcm/2-0.pdf"},
	"plan-emergency":          {Title: "1 TAC 353.4, Managed care organization requirements concerning out-of-network providers", Section: "(c)(2)(C) and (D)", URL: "https://law.cornell.edu/regulations/texas/1-Tex-Admin-Code-SS-353-4"},
	"plan-authorization":      {Title: "Superior HealthPlan Clinical Policy TX.CP.MP.507, Non-emergency ambulance (STAR, STAR+PLUS, STAR Health, STAR Kids, CHIP)", Section: "Description and Policy A", URL: "https://www.ambetterhealth.com/content/dam/centene/Superior/Provider/clinical-policies/TX.CP.MP.507.pdf"},
	"plan-dual":               {Title: "Superior HealthPlan policy TX.UM.10.07, Handling authorizations for transportation", Section: "C", URL: "https://Ambetter.SuperiorHealthPlan.com/content/dam/centene/Superior/policies/clinical-policies/Handling_Authorizations_for_Transportation_%20TX.UM.10.07%20-%20508.pdf"},
	"plan-modifiers":          {Title: "Community Health Choice, Provider Claims and Billing Guidelines, January 2026", Section: "Services modifiers", URL: "https://provider.communityhealthchoice.org/wp-content/uploads/sites/2/2026/02/Provider-Claims-Billing-Guidelines-Jan-2026.pdf"},
	"tx-extras":               {Title: "Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026", Section: "2.2, 2.2.5, 2.4.2.1, 2.4.9 and 2.4.11", URL: urlTMHP},
	"tx-in-place":             {Title: "Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026", Section: "2.2.2.2, 2.2.6.10 and 2.4.7.2", URL: urlTMHP},
	"tx-alternative":          {Title: "Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026", Section: "2.2.2.1, 2.4.4.2 and 2.4.7.1", URL: urlTMHP},
	"tx-emergency-codes":      {Title: "Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026", Section: "2.4.6", URL: urlTMHP},
	"tx-hospital-npi":         {Title: "Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026", Section: "2.4.1 and 2.4.4.2", URL: urlTMHP},
	"tx-inpatient":            {Title: "Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026", Section: "2.2", URL: urlTMHP},
	"tx-nursing":              {Title: "Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026", Section: "2.2.6.8", URL: urlTMHP},
	"tx-not-needed":           {Title: "Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026", Section: "2.2.6.7", URL: urlTMHP},
	"tx-restraint":            {Title: "Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026", Section: "2.3", URL: urlTMHP},
	"ma-ambulance":            {Title: "42 CFR 422.113, Special rules for ambulance services, emergency and urgently needed services", Section: "(a) and (b)(2)", URL: cfr("422.113")},
	"ma-no-contract":          {Title: "CMS, Provider Payment Dispute Resolution for Non-Contracted Providers", Section: "All", URL: "https://www.cms.gov/medicare/enrollment-renewal/health-plans/dispute-resolution"},
	"comp-form":               {Title: "28 TAC 133.10, Required Billing Forms/Formats (Texas workers' compensation)", Section: "(f)(1)", URL: "https://www.law.cornell.edu/regulations/texas/28-Tex-Admin-Code-SS-133-10"},
	"comp-deadline":           {Title: "28 TAC 133.20, Medical Bill Submission by Health Care Provider (Texas workers' compensation)", Section: "(b)", URL: "https://www.law.cornell.edu/regulations/texas/28-Tex-Admin-Code-SS-133-20"},
	"comp-electronic":         {Title: "28 TAC 133.502, Electronic Medical Billing Supplemental Data Requirements", Section: "(a)", URL: "https://regulations.justia.com/states/texas/title-28/part-2/chapter-133/subchapter-g/section-133-502"},
	"comp-fee":                {Title: "Texas DWC medical fee dispute decision M4-25-0536, June 13, 2025 (ground ambulance)", Section: "Findings", URL: "https://www.tdi.texas.gov/medcases/medfee25/m4250536.pdf"},
	"tx-110-days":             {Title: "Texas Medicaid Provider Procedures Manual, Section 6: Claims Filing, December 2026", Section: "6.1.4", URL: urlTMHP6},
	"tx-comments":             {Title: "Texas Medicaid Provider Procedures Manual, Section 6: Claims Filing, December 2026", Section: "6.2.3 (claim filing errors)", URL: urlTMHP6},
	"tx-one-number":           {Title: "Texas Medicaid Provider Procedures Manual, Section 6: Claims Filing, December 2026", Section: "6.4.2.6", URL: urlTMHP6},
	"tx-newborn":              {Title: "Texas Medicaid Provider Procedures Manual, Section 6: Claims Filing, December 2026", Section: "6.2.3.1 and 6.4.2.7", URL: urlTMHP6},
	"external-cause":          {Title: "ICD-10-CM Official Guidelines for Coding and Reporting, FY 2027", Section: "I.C.20.a.6", URL: "https://ftp.cdc.gov/pub/Health_Statistics/NCHS/Publications/ICD10CM/2027/ICD-10-CM-October-1-2026-FY27-Guidelines.pdf"},
	"msp-hospital":            {Title: "Medicare Secondary Payer Manual, chapter 3", Section: "30.4, 40.1.2, 40.2, 40.3.1 and 50", URL: "https://www.cms.gov/Regulations-and-Guidance/Guidance/Manuals/Downloads/msp105c03.pdf"},
	"msp-hospital-reasons":    {Title: "CMS Transmittals 116 MSP and 13932 OTN: the insurer's reasons on a hospital's claim", Section: "8486.5 and 14553", URL: "https://www.cms.gov/regulations-and-guidance/guidance/transmittals/downloads/r116msp.pdf"},
	"cah-ambulance":           {Title: "CMS Transmittal 2102: ambulances of critical access hospitals (Claims Processing Manual, chapter 4, 250.5)", Section: "condition code B2", URL: "https://cms.gov/regulations-and-guidance/guidance/transmittals/downloads/r2102cp.pdf"},
	"miles-past":              {Title: "Medicare Claims Processing Manual, chapter 15", Section: "30.2.4", URL: urlCh15},
	"miles-past-supplier":     {Title: "Noridian (a Medicare contractor), Ambulance Mileage, Part B", Section: "Non Reimbursable Situations", URL: "https://med.noridianmedicare.com/web/jfb/specialties/ambulance/mileage"},
	"msp-prompt":              {Title: "CMS Transmittal 85 MSP: conditional payments after no-fault, liability and workers' compensation insurers", Section: "7355", URL: "https://cms.gov/regulations-and-guidance/guidance/transmittals/downloads/r85msp.pdf"},
	"msp-reasons":             {Title: "CMS Transmittal 13706 OTN: reasons of an earlier insurer that Medicare Part B refuses, from July 6, 2026", Section: "14318.2 to 14318.4.1", URL: "https://www.cms.gov/files/document/r13706otn.pdf"},
	"msp-chart":               {Title: "First Coast (a Medicare contractor), Quick reference chart for Medicare Secondary Payer claims; Medicare Secondary Payer Manual, chapter 3, 30.5", Section: "the chart", URL: "https://medicare.fcso.com/claims/quick-reference-chart-medicare-secondary-payer-msp-claims"},
	"no-payment-claim":        {Title: "Medicare Claims Processing Manual, chapter 1", Section: "60.1.3", URL: "https://www.cms.gov/Regulations-and-Guidance/Guidance/Manuals/Downloads/clm104c01.pdf"},
	"icd-list":                {Title: "ICD-10-CM code files of CMS and CDC, fiscal years 2024 to 2027", Section: "the list in force on the day of the trip", URL: "https://www.cms.gov/medicare/coding-billing/icd-10-codes"},
	"icd-guidelines":          {Title: "ICD-10-CM Official Guidelines for Coding and Reporting", Section: "I.C.19.a, 7th characters", URL: "https://www.cms.gov/medicare/coding-billing/icd-10-codes"},
	"zip-list":                {Title: "CMS ZIP code to carrier locality file, used to price ambulance trips", Section: "the year of the trip", URL: "https://www.cms.gov/medicare/payment/fee-schedules/ambulance"},
	"payer-order-advantage":   {Title: "42 CFR 422.108, Medicare secondary payer (MSP) procedures", Section: "(b)(1)", URL: cfr("422.108")},
	"plan-order":              {Title: "28 TAC 3.3507, Rules for COB and Order of Benefits", Section: "(d)(1) to (3)", URL: "https://www.law.cornell.edu/regulations/texas/28-Tex-Admin-Code-SS-3-3507"},
	"tx-calendar":             {Title: "TMHP, Filing Deadline Calendar for 2027", Section: "95 days", URL: "https://tmhp.com/sites/default/files/file-library/medicaid/tort/2027%20Filing%20Deadline%20Calendar.pdf"},
	"comp-approval":           {Title: "28 TAC 134.600, Preauthorization of health care", Section: "(p)", URL: "https://texasworker.com/admin_code/134-600/"},
	"medicaid-in-full":        {Title: "Texas Administrative Code, Title 1", Section: "354.1131, payment in full", URL: "https://regulations.justia.com/states/texas/title-1/part-15/chapter-354/subchapter-a/division-11/section-354-1131"},
	"patient-paid":            {Title: "Stedi, 837 professional claim guide", Section: "Loop 2300: AMT with F5, DTP with 435", URL: "https://www.stedi.com/edi/hipaa/transaction-set/837-Q1"},
	"medicaid-in-full-any":    {Title: "42 CFR 447.15, Acceptance of State payment as payment in full", Section: "Whole section", URL: "https://www.ecfr.gov/current/title-42/section-447.15"},
	"emergency-mark":          {Title: "Colorado, Emergency Medical Transportation Billing Manual", Section: "EMG indicator", URL: "https://hcpf.colorado.gov/emt-manual"},
	"reopen":                  {Title: "42 CFR 405.980, Reopening of initial determinations", Section: "(a)(3), (c)", URL: "https://www.ecfr.gov/current/title-42/section-405.980"},
	"overpaid-60-days":        {Title: "42 CFR 401.305, Requirements for reporting and returning of overpayments", Section: "(b)", URL: "https://www.ecfr.gov/current/title-42/section-401.305"},
	"lower-of":                {Title: "42 CFR 414.610, Basis of payment (ambulance fee schedule)", Section: "(a)", URL: "https://www.ecfr.gov/current/title-42/section-414.610"},
	"payer-order":             {Title: "42 CFR 411.20 and 411.32, Medicare as secondary payer", Section: "411.20(a), 411.32(a)", URL: cfr("411.20")},
	"payer-order-age":         {Title: "42 CFR 411.172, group health plans and age", Section: "(a)", URL: cfr("411.172")},
	"payer-order-disabled":    {Title: "42 CFR 411.101 and 411.206, large group health plans and disability", Section: "411.101, 411.206(a)", URL: cfr("411.206")},
	"payer-order-esrd":        {Title: "42 U.S.C. 1395y(b)(1)(C) and 42 CFR 411.162", Section: "30-month period", URL: "https://www.law.cornell.edu/uscode/text/42/1395y"},
	"medigap":                 {Title: "42 CFR 403.205, Medicare supplemental policy", Section: "(a)", URL: cfr("403.205")},
	"medicaid-last":           {Title: "42 CFR 433.139, Payment of claims", Section: "(b)", URL: cfr("433.139")},
	"duplicates":              {Title: "Medicare Claims Processing Manual, chapter 1", Section: "120.2 B and 120.3", URL: urlCh1},
	"deadline-medicare":       {Title: "42 CFR 424.44, Time limits for filing claims", Section: "(a), (b) and (c)", URL: cfr("424.44")},
	"deadline-feb29":          {Title: "Medicare Claims Processing Manual, chapter 1", Section: "70.1 and 70.3", URL: urlCh1},
	"deadline-tx-medicaid":    {Title: "1 Tex. Admin. Code 354.1003", Section: "(a) and (d)", URL: "https://www.law.cornell.edu/regulations/texas/1-Tex-Admin-Code-SS-354-1003"},
	"deadline-tx-plans":       {Title: "28 Tex. Admin. Code 21.2806", Section: "(a)", URL: "https://www.law.cornell.edu/regulations/texas/28-Tex-Admin-Code-SS-21-2806"},
	"assignment":              {Title: "42 CFR 414.610, Basis of payment", Section: "(b)", URL: cfr("414.610")},
	"npi":                     {Title: "45 CFR 162.406, Standard unique health identifier for health care providers", Section: "(a)", URL: cfr("162.406")},
	"edits":                   {Title: "CMS Transmittal 1947, 837P 005010X222A1 edits", Section: "the edit for this field", URL: urlEdits},
	"institutional":           {Title: "Medicare Claims Processing Manual, chapter 15", Section: "30 and 30.2", URL: urlCh15},
	"institutional-codes":     {Title: "Medicare Claims Processing Manual, chapter 15", Section: "30.2 and 30.2.1", URL: urlCh15},
	"institutional-attending": {Title: "Medicare Claims Processing Manual, chapter 15", Section: "30.2.1 F", URL: urlCh15},
	"institutional-edits":     {Title: "CMS Transmittal 10424, 837I 005010X223A2 edits", Section: "the edit for this field", URL: "https://www.cms.gov/files/document/r10424otn.pdf"},
	"tx-form":                 {Title: "Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026", Section: "2.4.3.2 and the claim form section", URL: urlTMHP},
	"note-field":              {Title: "CMS Medicare Billing training for the CMS-1500 and 837P", Section: "Key Fields in Loop 2300, loop 2300 NTE and item 19", URL: "https://www.cms.gov/Outreach-and-Education/MLN/WBT/MLN4462429-MLN-WBT-1500/1500/lesson05/03/index.html"},
	"office-ally":             {Title: "Office Ally 837P Companion Guide, revised 01/25/2023", Section: "3 to 9 and appendices A to C", URL: urlOA},
	"status-codes":            {Title: "X12 Claim Status Category Codes and Claim Status Codes", Section: "A0 to A8", URL: "https://x12.org/codes/claim-status-category-codes"},
	"999-codes":               {Title: "CMS Encounter Data Submission guide, Appendix 4B, 999 acknowledgement", Section: "IK5, AK9", URL: "https://www.hhs.gov/guidance/sites/default/files/hhs-guidance-documents/Appendix_4B_Ack_Report_999_20190321.pdf"},
}

func init() {
	for id, s := range sources {
		s.ID = id
		sources[id] = s
	}
	for _, u := range Unverified {
		sources[u.ID] = Source{ID: u.ID, Title: "No official source found. " + u.Topic, Section: "see the unverified list"}
	}
}

// Src looks sources up by name. An unknown name is a programming mistake.
func Src(ids ...string) []Source {
	out := make([]Source, len(ids))
	for i, id := range ids {
		s, ok := sources[id]
		if !ok {
			panic("no source called " + id)
		}
		out[i] = s
	}
	return out
}

// AllSources lists every source, for the README and the command line.
func AllSources() []Source {
	out := []Source{}
	for _, s := range sources {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// UnverifiedItem is something the engine needed to know and could not confirm
// from an official page. WhatWeDo is the cautious behaviour chosen instead.
type UnverifiedItem struct {
	ID       string `json:"id"`
	Topic    string `json:"topic"`
	WhatWeDo string `json:"what_the_engine_does"`
}

var Unverified = []UnverifiedItem{
	{"U01", "The X12 implementation guides (TR3) for the 837P, 999 and 277CA are sold by X12 and were not read.", "The 837P follows CMS's published edit list and Office Ally's guide. The files pass the open-source checker pyx12, but not yet a certified X12 validator."},
	{"U02", "Medicare Advantage rules for PCS, signatures, mileage rounding, authorization and deadlines.", "Holds unless the plan's own contract terms are entered under payers[].contract. A plan that wants a certification is held to Medicare's 60 days for repeating trips, because 42 CFR 422.101(b)(2) ties these plans to Medicare's coverage conditions. Enter pcs_days_for_repeating_trips if the contract says otherwise."},
	{"U03", "Commercial, auto, liability, workers' compensation and other-state Medicaid rules, apart from the Texas 95-day limit.", "Holds unless the terms are entered under payers[].contract."},
	{"U04", "Which procedures each State reserves for ALS staff.", "Uses each agency's own als_procedures and bls_procedures lists. A procedure on neither list holds the trip."},
	{"U05", "Whether Novitas, Medicare's contractor for Texas, wants the miles past the nearest facility the way another contractor (Noridian) prints it: A0888 with the letters and GY, next to A0425. The manual says it for hospitals.", "Holds the trip until a named person enters the nearer facility and its miles. Then it bills those miles, and the rest as A0888 with GY if the agency has a price for A0888."},
	{"U06", "The modifier letter for an emergency center that belongs to no hospital, of which Texas has many, and for the public health emergency destinations. No page names the letter for a critical access hospital or a rural emergency hospital either, but the regulation lists both with hospitals.", "Uses H for both kinds of hospital. Uses D for the emergency center, says so, and treats a ride there as one Medicare does not cover. Holds the rest."},
	{"U07", "Whether a trip to a transfer point is covered when another ground ambulance takes over there. The manual settles it only for an air ambulance.", "Bills to the transfer point when an air ambulance took over. Holds the others for a person."},
	{"U08", "How far charted miles may differ from the map.", "Compares only when the agency sets map_tolerance_percent, and says it is the agency's own limit."},
	{"U09", "Mileage rounding for any payer other than Medicare. Texas Medicaid says only to bill the actual miles.", "Sends the recorded miles when they have at most one decimal. Holds when they have more."},
	{"U10", "Where on the 837P to say that the PCS is on file. The regulation requires it but does not name the field.", "Puts it in the claim note, NTE with code CER. Ask the Medicare contractor before going live."},
	{"U11", "PCS for a patient who lives at home and is under a physician's direct care. The regulation covers facility residents and patients with no direct physician care.", "Asks for the PCS."},
	{"U12", "Which holidays move the Texas Medicaid deadline after 2027. Its manual lists those of 2026, and its calendar for 2027 was read in part, in a search service's excerpts.", "Uses the same holidays in other years: New Year, Martin Luther King Jr. Day, Presidents' Day, Memorial Day, June 19, July 4, Labor Day, Columbus Day, Veterans Day, Thanksgiving and the day after, and December 24 to 26. A holiday on a weekend is not moved, but for July 4 on a Sunday. 77 days from the calendars of 2024 to 2027 come out the same."},
	{"U13", "Order of two plans of the same kind when the record does not settle it: two plans of the patient's own from two jobs, or two parents' plans for a child.", "Puts the patient's own plan before one through somebody else, and a plan from a current job before a retiree's (28 TAC 3.3507). Holds otherwise, unless payer_order_proof says how the order was confirmed."},
	{"U14", "The claim filing code for Medicare Advantage and other plans.", "Holds unless claim_filing_code is entered. Medicare uses MB, which CMS requires."},
	{"U15", "The published meanings of the ambulance condition codes (CRC) and transport reason codes (CR104). CMS lists the allowed values only.", "Uses the meanings printed in public X12 code tables. Confirm them against the licensed guide."},
	{"U16", "Whether Texas Medicaid wants ET before or after the origin and destination letters.", "Puts the origin and destination letters first."},
	{"U17", "Whether TMHP reads the electronic claim note for what the paper form asks in Block 19. Its manual says that the first 40 characters of the comment on an ambulance claim are read (6.2.3), and not which words it looks for.", "Keeps the note within 40 characters, or sends the claim to paper. For a death before loading the note gives the day and time, and the modifier is Medicare's QL."},
	{"U18", "Patient signature rules for payers other than Medicare.", "Does not check the signature rule. It still needs the assignment and release answers that the 837P carries."},
	{"U19", "Office Ally's own error code numbers and the section headings inside its text reports.", "Shows the text to a person. Never corrects a claim from it."},
	{"U20", "Whether Office Ally's inbound folder accepts a temporary name followed by a rename, and Office Ally's SSH host key.", "Uploads under the final name and checks the size. Refuses to connect without a host key that a person entered."},
	{"U21", "Which 277CA identifiers Office Ally returns for a claim sent twice under one claim_id.", "Matches the file number first. If two sends could match, a person decides."},
	{"U22", "Whether a diagnosis or ZIP code is real after the lists end: September 30, 2027 for diagnoses and the end of 2027 for ZIP codes. CMS brings out new ones every quarter or year.", "Checks both against the lists up to those days. After them it checks only how the code is written. The coding part builds the lists."},
	{"U23", "Order among auto, liability and workers' compensation when more than one applies.", "Holds unless payer_order_proof says how the order was confirmed."},
	{"U24", "Whether a form that a representative signed before the trip covers later trips. Medicare says that a statement on file lasts until the patient or the representative takes it back, but it also wants to know why the patient could not sign that day.", "Holds the trip. A form the patient signed counts when it says that it covers later trips."},
	{"U25", "Whether Texas Medicaid ever wants its own authorization after Medicare or a Medicare Advantage plan has covered the trip. The handbook asks for one in case Medicare denies, and has a separate line for STAR+PLUS.", "Does not ask once the first payer has covered every line, unless star_plus is marked. Asks after a denial."},
	{"U26", "What each commercial, auto, liability and workers' compensation payer wants on its paper forms beyond the national instructions, and where it wants them mailed.", "Follows the national instructions. Prints nothing without a mailing address that a person entered."},
	{"U27", "Which of VA and the patient's other coverage to bill first when VA did not approve the trip. It depends on whether VA treats the condition as service-connected.", "Holds unless payer_order_proof says how the order was confirmed. The payer listed first is then billed first."},
	{"U28", "Whether the 180 days the law gives for care that VA approved also cover ambulance trips, and how VA wants miles rounded.", "Uses 180 days and says so. Sends the recorded miles when they have at most one decimal."},
	{"U29", "The newest TRICARE ambulance pages. TRICARE's manual site refused our reader, so older editions were read through a search service.", "Uses the federal regulation for payer order, deadline and the closest facility. Uses the older manuals for miles, military hospitals and care without a transport."},
	{"U30", "How each payer wants a call without a transport billed (A0998): with which letters, and whether it wants an earlier payer's refusal first. Published policies disagree.", "Asks for the letters once per plan. Passes over Medicare, Texas Medicaid and VA, which pay for rides only. Holds when any other payer comes first."},
	{"U31", "How to attach a Medicare Advantage plan's explanation of benefits to a Texas Medicaid claim through Office Ally. Texas Medicaid's guide asks for an electronic attachment (275).", "Sends the claim without it and says so."},
	{"U32", "Office Ally's payer IDs for hospital claims, which can differ from those for ambulance claims.", "Uses the payer ID on the trip. Check it against the institutional column of Office Ally's payer list."},
	{"U33", "The hospital claim beyond Medicare's ambulance chapter: the national code book (NUBC) is sold and was not read. That covers visit type, point of origin and patient status, accidents, and a hospital that is the second payer's biller.", "Takes the codes from the hospital's own billing office. Holds work accidents that no insurance covers, claims to anybody but Medicare after another payer, and care without a transport."},
	{"U34", "Whether every health plan that runs Texas Medicaid wants the same ambulance modifiers and authorizations as Texas Medicaid itself. The state binds them all to its filing times and to paying emergencies without authorization. The policy on planned trips is one plan's, and the list of modifiers is another's.", "Bills them all like Texas Medicaid: ET for an emergency, GM and the other patients' names, and an authorization for a planned trip. The plan's contract can say otherwise about the authorization, the certification and the days to file."},
	{"U35", "What Texas Medicaid wants as the charge on Q3014, which it calls informational, when treatment in place was by telehealth.", "Uses the agency's price for Q3014, or no charge when it has none."},
	{"U36", "How long a Medicare Advantage plan must give an agency it has no contract with. UnitedHealthcare's 2026 guide says such plans have to allow 365 days from the service. No CMS page that says so was found.", "Uses 365 days when the coverage says no_contract. A limit under the plan's contract goes first."},
	{"U37", "Whether a planned ambulance ride needs an authorization under Texas workers' compensation. The Division's list (28 TAC 134.600(p)) names no ambulance, but it takes in care that the treatment guidelines do not address.", "Does not ask for one, and says so in a note on a planned ride. An authorization on file goes on the claim."},
	{"U38", "Whether Office Ally passes a work accident claim on to Texas insurers with the employer as the policy holder and the insurer's claim number in the patient's part (REF Y4). The X12 guide for these claims is sold and was not read. The outside checker accepts the file.", "Writes them that way, and UNKNOWN when nobody knows the claim number, as Texas asks."},
	{"U39", "How an electronic claim tells Texas Medicaid that another insurer has not answered in 110 days. The guide to claim files has places for a payment, a denial and a denial by phone, and none for silence.", "Puts such a claim on paper, with a statement of the day the insurer was billed."},
	{"U40", "A hospital's claim to Medicare after another insurer: which occurrence code a no-fault or liability insurer gets (02 and 03 here), that the insurer's reasons go on the claim and not on its lines, and the two-letter remarks codes when it paid nothing. Two of Medicare's contractors publish slightly different tables.", "Writes value codes 12, 13, 14, 15, 43 or 47, 44, occurrence codes 02, 03, 04, 24 and 33 and condition codes 02, 06 and 77 from the answer. Holds every reason outside a short list, money taken back, and more than one earlier insurer. Ask the Medicare contractor to look at the first such claim."},
	{"U41", "Which reason code belongs on a claim to Medicare when the first insurer has not answered in 120 days. The claim has to add up, so it needs one. Novitas, the contractor for Texas, says to choose the code that fits best.", "Writes OA 192 for the whole charge, $0.00 paid, and the day the 120 days were over as the day of the answer. The claim note says that nobody answered. Ask Novitas which code it wants."},
}
