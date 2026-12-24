package playbook

// SampleDocument represents a realistic sample contract bundled with a regulation preset for instant demos.
type SampleDocument struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Filename string `json:"filename"`
	Format   string `json:"format"`
	PresetID string `json:"preset_id"`
	Text     string `json:"text"`
}

// Preset represents a built-in Singapore legal regulation playbook with an associated Elefant search query.
type Preset struct {
	ID            string           `json:"id"`
	Label         string           `json:"label"`
	DocumentType  string           `json:"document_type"`
	DefaultQuery  string           `json:"default_query"`
	Description   string           `json:"description"`
	Stances       []string         `json:"stances"`
	DefaultStance string           `json:"default_stance"`
	Playbook      Playbook         `json:"playbook"`
	Samples       []SampleDocument `json:"samples"`
}

// RegulatoryUpdate represents a concise Singapore statutory or LegalTech reference update for the Updates tab.
type RegulatoryUpdate struct {
	ID       string `json:"id"`
	Date     string `json:"date"`
	Category string `json:"category"`
	Title    string `json:"title"`
	Summary  string `json:"summary"`
	URL      string `json:"url"`
}

const standardDisclaimer = "PORTFOLIO DEMO ONLY - NOT LEGAL ADVICE. Rules and statutory references must be reviewed by a Singapore-qualified Advocate & Solicitor before reliance."

// PresetPlaybooks returns all offline-ready Singapore regulatory playbooks with matched demo sample contracts.
// The default Residential Tenancy playbook is always loaded first from the embedded JSON.
func PresetPlaybooks() ([]Preset, error) {
	tenancyPB, err := DefaultPlaybook()
	if err != nil {
		return nil, err
	}

	return []Preset{
		{
			ID:            "sg-tenancy",
			Label:         "Residential Tenancy (Default)",
			DocumentType:  "Residential Tenancy Agreement",
			DefaultQuery:  "Stamp Duties Act Distress Act residential tenancy Singapore",
			Description:   "Singapore residential lease checks covering Stamp Duties Act 1929, URA/HDB minimum stay & occupancy caps, Distress Act 1934, CEA conventions, PDPA, and SCT.",
			Stances:       []string{"Tenant", "Landlord"},
			DefaultStance: "Tenant",
			Playbook:      *tenancyPB,
			Samples: []SampleDocument{
				{
					ID:       "tenancy-traps",
					Label:    "Non-Compliant Tenancy (Traps)",
					Filename: "Sample_NonCompliant_Tenancy.docx",
					Format:   "docx",
					PresetID: "sg-tenancy",
					Text:     sampleTenancyNonCompliant,
				},
				{
					ID:       "tenancy-standard",
					Label:    "CEA Standard Compliant Tenancy",
					Filename: "Sample_CEA_Standard_Tenancy.docx",
					Format:   "docx",
					PresetID: "sg-tenancy",
					Text:     sampleTenancyCompliant,
				},
			},
		},
		{
			ID:            "sg-employment",
			Label:         "Employment Act 1968",
			DocumentType:  "Employment Agreement",
			DefaultQuery:  "Employment Act 1968 termination notice salary restraint of trade Singapore",
			Description:   "Core Singapore employment contract compliance checks under the Employment Act 1968, CPF obligations, and restraint of trade case law.",
			Stances:       []string{"Employee", "Employer"},
			DefaultStance: "Employee",
			Playbook:      Playbook{
				Name:         "Singapore Employment Playbook (Employment Act 1968)",
				DocumentType: "Employment Agreement",
				Jurisdiction: "Singapore",
				Disclaimer:   standardDisclaimer,
				Rules: []Rule{
					{
						ID:                   "SG-EMP-01",
						Category:             "Key Employment Terms",
						Title:                "Written Key Employment Terms (KETs) Completeness",
						Enabled:              true,
						TargetPosition:       "Contract clearly specifies job title, duties, start date, salary period, basic salary, fixed allowances, leave entitlements, and notice period in writing within 14 days of employment start.",
						UnacceptableTriggers: "Omits basic salary, notice period, leave entitlements, or allows unilateral retroactive pay cuts.",
						StatuteReference:     "Employment Act 1968, s. 95A (Key Employment Terms)",
						Severity:             SeverityHigh,
					},
					{
						ID:                   "SG-EMP-02",
						Category:             "Salary & Deductions",
						Title:                "Timely Salary Payment & Authorised Deductions Only",
						Enabled:              true,
						TargetPosition:       "Salary is paid at least once a month within 7 days after the salary period, and deductions are strictly limited to categories authorised under the Employment Act 1968.",
						UnacceptableTriggers: "Allows arbitrary withholding of final salary, unlawful monetary fines, or deductions exceeding statutory caps.",
						StatuteReference:     "Employment Act 1968, s. 21 & s. 27 (Authorised Deductions)",
						Severity:             SeverityHigh,
					},
					{
						ID:                   "SG-EMP-03",
						Category:             "Termination & Notice",
						Title:                "Mutual Termination Notice & Statutory Minimums",
						Enabled:              true,
						TargetPosition:       "Notice period is identical for both employer and employee and meets statutory minimums (at least 1 day to 4 weeks depending on length of service) or salary in lieu.",
						UnacceptableTriggers: "Asymmetric notice periods (e.g., employee must give 3 months while employer gives 1 week) or summary dismissal without due inquiry.",
						StatuteReference:     "Employment Act 1968, s. 10 & s. 14 (Termination & Misconduct Inquiry)",
						Severity:             SeverityHigh,
					},
					{
						ID:                   "SG-EMP-04",
						Category:             "Restraint of Trade",
						Title:                "Reasonable Scope of Non-Compete & Non-Solicitation",
						Enabled:              true,
						TargetPosition:       "Any post-termination restraint is strictly tailored in duration (typically 3-12 months), geography, and business scope to protect a legitimate proprietary interest.",
						UnacceptableTriggers: "Blanket worldwide multi-year non-compete banning the employee from working in their profession across all industries.",
						StatuteReference:     "Singapore Common Law Restraint of Trade (Man Financial (S) Pte Ltd v Wong Bark Chuan David [2008] 1 SLR(R) 663)",
						Severity:             SeverityMedium,
					},
					{
						ID:                   "SG-EMP-05",
						Category:             "Statutory Leave & CPF",
						Title:                "Annual Leave, Sick Leave & CPF Compliance",
						Enabled:              true,
						TargetPosition:       "Grants at least statutory annual leave (7+ days) and paid outpatient/hospitalisation sick leave, and makes mandatory CPF contributions for eligible Singapore Citizens/PRs.",
						UnacceptableTriggers: "Attempts to contract out of statutory paid leave or misclassifies CPF-eligible employees to avoid statutory contributions.",
						StatuteReference:     "Employment Act 1968 (s. 88A, s. 89) & Central Provident Fund Act 1953",
						Severity:             SeverityHigh,
					},
					{
						ID:                   "SG-EMP-06",
						Category:             "Employee Personal Data",
						Title:                "PDPA Employee Data & Monitoring Notice",
						Enabled:              true,
						TargetPosition:       "Employee personal data and NRIC/FIN are collected solely for HR administration, IRAS/CPF reporting, and reasonable evaluative purposes in compliance with the PDPA.",
						UnacceptableTriggers: "Grants employer unrestricted right to sell or disclose employee personal data to unrelated commercial third parties.",
						StatuteReference:     "Personal Data Protection Act 2012 (PDPA), s. 13 & First Schedule",
						Severity:             SeverityLow,
					},
				},
			},
			Samples: []SampleDocument{
				{
					ID:       "employment-traps",
					Label:    "Non-Compliant Employment Contract (Traps)",
					Filename: "Sample_NonCompliant_Employment.docx",
					Format:   "docx",
					PresetID: "sg-employment",
					Text:     sampleEmploymentNonCompliant,
				},
			},
		},
		{
			ID:            "sg-pdpa",
			Label:         "PDPA 2012 (Data Protection)",
			DocumentType:  "Data Processing / Privacy Agreement",
			DefaultQuery:  "Personal Data Protection Act 2012 consent breach notification transfer Singapore",
			Description:   "Singapore PDPA 2012 compliance audit for Data Processing Addenda (DPAs), vendor agreements, and privacy clauses.",
			Stances:       []string{"Data Controller (Client)", "Data Processor (Vendor)"},
			DefaultStance: "Data Controller (Client)",
			Playbook:      Playbook{
				Name:         "Singapore PDPA 2012 Compliance Playbook",
				DocumentType: "Data Processing / Services Agreement",
				Jurisdiction: "Singapore",
				Disclaimer:   standardDisclaimer,
				Rules: []Rule{
					{
						ID:                   "SG-PDPA-01",
						Category:             "Consent & Purpose",
						Title:                "Consent & Purpose Limitation Obligation",
						Enabled:              true,
						TargetPosition:       "Personal data is collected, used, and disclosed only with valid consent (or a statutory exception) and strictly for purposes a reasonable person would consider appropriate.",
						UnacceptableTriggers: "Blanket permission to monetize, resell, or reuse personal data for unrelated secondary marketing without consent.",
						StatuteReference:     "Personal Data Protection Act 2012, s. 13, s. 14 & s. 18",
						Severity:             SeverityHigh,
					},
					{
						ID:                   "SG-PDPA-02",
						Category:             "NRIC / National IDs",
						Title:                "Restriction on NRIC/FIN Collection & Retention",
						Enabled:              true,
						TargetPosition:       "NRIC, FIN, or passport numbers are collected only where required by law or strictly necessary to establish identity to a high degree of fidelity.",
						UnacceptableTriggers: "Requires routine collection or physical retention of NRIC copies for low-risk commercial or marketing sign-ups.",
						StatuteReference:     "PDPC Advisory Guidelines on the PDPA for NRIC and Other National Identification Numbers",
						Severity:             SeverityHigh,
					},
					{
						ID:                   "SG-PDPA-03",
						Category:             "Security & Retention",
						Title:                "Reasonable Security Arrangements & Retention Limit",
						Enabled:              true,
						TargetPosition:       "Processor implements reasonable technical and organisational security safeguards and ceases retention or anonymises personal data once business/legal purposes end.",
						UnacceptableTriggers: "Disclaims all data security obligations or permits indefinite retention of unencrypted personal data after contract termination.",
						StatuteReference:     "Personal Data Protection Act 2012, s. 24 (Protection) & s. 25 (Retention Limitation)",
						Severity:             SeverityHigh,
					},
					{
						ID:                   "SG-PDPA-04",
						Category:             "Breach Notification",
						Title:                "Mandatory Data Breach Notification & Assessment",
						Enabled:              true,
						TargetPosition:       "Data intermediary notifies the organisation without undue delay (typically within 24 hours) upon discovering a data breach so PDPC can be notified within 3 calendar days if notifiable.",
						UnacceptableTriggers: "Omits breach notification timelines, delays reporting beyond 72 hours, or shifts all regulatory notification liability without cooperation.",
						StatuteReference:     "Personal Data Protection Act 2012, Part 6A (s. 26A-26E)",
						Severity:             SeverityHigh,
					},
					{
						ID:                   "SG-PDPA-05",
						Category:             "Cross-Border Transfers",
						Title:                "Transfer Limitation Obligation (Comparable Protection)",
						Enabled:              true,
						TargetPosition:       "Overseas transfers of personal data require legally enforceable obligations (e.g., ASEAN Model Contractual Clauses or binding rules) ensuring a standard of protection comparable to the PDPA.",
						UnacceptableTriggers: "Allows unrestricted transfer to sub-processors in any jurisdiction without contractual safeguards or prior notice.",
						StatuteReference:     "Personal Data Protection Act 2012, s. 26 & PDPA Regulations 2021",
						Severity:             SeverityMedium,
					},
					{
						ID:                   "SG-PDPA-06",
						Category:             "Access & Correction",
						Title:                "Assistance with Access, Correction & Withdrawal Requests",
						Enabled:              true,
						TargetPosition:       "Vendor provides reasonable assistance to fulfil individuals' statutory access, correction, and consent-withdrawal requests within statutory timeframes.",
						UnacceptableTriggers: "Excludes support for individual data rights or imposes prohibitive fees to retrieve client data.",
						StatuteReference:     "Personal Data Protection Act 2012, s. 16, s. 21 & s. 22",
						Severity:             SeverityMedium,
					},
				},
			},
			Samples: []SampleDocument{
				{
					ID:       "pdpa-traps",
					Label:    "Non-Compliant Data Processing Addendum (Traps)",
					Filename: "Sample_NonCompliant_PDPA_DPA.pdf",
					Format:   "pdf",
					PresetID: "sg-pdpa",
					Text:     samplePDPANonCompliant,
				},
			},
		},
		{
			ID:            "sg-nda",
			Label:         "Commercial / Mutual NDA",
			DocumentType:  "Non-Disclosure Agreement",
			DefaultQuery:  "breach of confidence confidentiality non-disclosure agreement Singapore",
			Description:   "Balanced Singapore Mutual NDA playbook grounded in Singapore breach of confidence jurisprudence and commercial standards.",
			Stances:       []string{"Receiving Party", "Disclosing Party", "Mutual (Balanced)"},
			DefaultStance: "Receiving Party",
			Playbook:      Playbook{
				Name:         "Singapore Commercial Mutual NDA Playbook",
				DocumentType: "Non-Disclosure Agreement",
				Jurisdiction: "Singapore",
				Disclaimer:   standardDisclaimer,
				Rules: []Rule{
					{
						ID:                   "SG-NDA-01",
						Category:             "Scope & Carve-Outs",
						Title:                "Standard Exclusions from Confidential Information",
						Enabled:              true,
						TargetPosition:       "Excludes information that is public without breach, already known, rightfully received from a third party without restriction, or independently developed without reference to Confidential Information.",
						UnacceptableTriggers: "Defines all disclosed information as perpetually confidential with no standard public-domain or independent-development carve-outs.",
						StatuteReference:     "Singapore Common Law Breach of Confidence (I-Admin (Singapore) Pte Ltd v Hong Ying Ting [2020] 1 SLR 1130)",
						Severity:             SeverityHigh,
					},
					{
						ID:                   "SG-NDA-02",
						Category:             "Permitted Purpose",
						Title:                "Clear Permitted Purpose & Need-to-Know Disclosure",
						Enabled:              true,
						TargetPosition:       "Restricts use strictly to evaluating the defined transaction and allows sharing with employees, directors, and professional advisers on a need-to-know basis bound by confidentiality.",
						UnacceptableTriggers: "Prohibits sharing with legal/financial advisers or fails to restrict commercial exploitation of disclosed materials.",
						StatuteReference:     "Singapore Commercial Contracting Standard",
						Severity:             SeverityHigh,
					},
					{
						ID:                   "SG-NDA-03",
						Category:             "Duration & Survival",
						Title:                "Definite Confidentiality Term (2-5 Years)",
						Enabled:              true,
						TargetPosition:       "Sets a clear confidentiality survival period (typically 2 to 5 years from disclosure or termination), with longer protection only for true trade secrets.",
						UnacceptableTriggers: "Perpetual confidentiality obligations applied indiscriminately to ordinary commercial information.",
						StatuteReference:     "Singapore Commercial Contracting Standard",
						Severity:             SeverityMedium,
					},
					{
						ID:                   "SG-NDA-04",
						Category:             "Compelled Disclosure",
						Title:                "Court / Regulatory Compelled Disclosure Carve-Out",
						Enabled:              true,
						TargetPosition:       "Permits disclosure required by law, court order, or stock exchange/regulatory authority, subject to prompt prior notice where legally permissible.",
						UnacceptableTriggers: "Treats legally mandated disclosure to Singapore courts or regulators as a breach of contract.",
						StatuteReference:     "Evidence Act 1893 / Singapore Regulatory Compliance Practice",
						Severity:             SeverityMedium,
					},
					{
						ID:                   "SG-NDA-05",
						Category:             "Return / Destruction",
						Title:                "Return or Destruction with Routine Backup Carve-Out",
						Enabled:              true,
						TargetPosition:       "Requires prompt return or certified destruction upon written request, allowing retention of one archival copy for legal compliance and automated IT backups.",
						UnacceptableTriggers: "Requires immediate purging of immutable disaster-recovery backups or omits any return/destruction obligation.",
						StatuteReference:     "Singapore Commercial Contracting Standard",
						Severity:             SeverityLow,
					},
					{
						ID:                   "SG-NDA-06",
						Category:             "Governing Law & Remedies",
						Title:                "Singapore Governing Law & Equitable Remedies",
						Enabled:              true,
						TargetPosition:       "Governed by the laws of the Republic of Singapore, submitting to Singapore Courts and acknowledging the right to seek injunctive or equitable relief without waiving defenses.",
						UnacceptableTriggers: "Foreign governing law/exclusive overseas venue or automatic liquidated damages disproportionate to actual loss.",
						StatuteReference:     "Civil Law Act 1909 & Singapore Courts Jurisdiction",
						Severity:             SeverityHigh,
					},
				},
			},
			Samples: []SampleDocument{
				{
					ID:       "nda-traps",
					Label:    "One-Sided Commercial NDA (Traps)",
					Filename: "Sample_OneSided_Commercial_NDA.docx",
					Format:   "docx",
					PresetID: "sg-nda",
					Text:     sampleNDANonCompliant,
				},
			},
		},
	}, nil
}

// RegulatoryUpdates returns lightweight, curated Singapore statutory & LegalTech watch items.
func RegulatoryUpdates() []RegulatoryUpdate {
	return []RegulatoryUpdate{
		{
			ID:       "SG-UPD-01",
			Date:     "Through 31 Dec 2026",
			Category: "URA / HDB",
			Title:    "Temporary Relaxation of Unrelated Occupancy Cap (Up to 8 Persons)",
			Summary:  "URA and HDB allow up to 8 unrelated occupants for larger private residential properties (>= 90 sqm strata area) and 4-room or larger HDB flats through 31 December 2026, subject to registration.",
			URL:      "https://www.ura.gov.sg",
		},
		{
			ID:       "SG-UPD-02",
			Date:     "Active",
			Category: "Stamp Duty",
			Title:    "Stamp Duties Act 1929 (s. 15 & s. 52) - Admissibility & 14-Day Stamping",
			Summary:  "Residential leases must be stamped via IRAS e-Stamping within 14 days of execution in Singapore (30 days if signed overseas) at 0.4% of total rent for leases up to 4 years; unstamped instruments are inadmissible in civil court.",
			URL:      "https://sso.agc.gov.sg/Act/SDA1929",
		},
		{
			ID:       "SG-UPD-03",
			Date:     "Active",
			Category: "PDPA",
			Title:    "PDPC Advisory Guidelines on Use of Personal Data in AI & NRIC Rules",
			Summary:  "Local-first document processing eliminates third-party cloud transfer risk under PDPA s. 26 and protects NRIC/FIN identifiers in unredacted contracts under PDPC NRIC Guidelines.",
			URL:      "https://www.pdpc.gov.sg",
		},
		{
			ID:       "SG-UPD-04",
			Date:     "Active",
			Category: "Disputes",
			Title:    "Small Claims Tribunals Act 1984 (s. 5) - Residential Lease Claims",
			Summary:  "SCT hears disputes arising from residential leases not exceeding 2 years for claims up to S$20,000 (or S$30,000 with written Memorandum of Consent). Avoid foreign arbitration clauses that strip SCT access.",
			URL:      "https://sso.agc.gov.sg/Act/SCTA1984",
		},
		{
			ID:       "SG-UPD-05",
			Date:     "Active",
			Category: "Employment",
			Title:    "Employment Act 1968 & Tripartite Restraint of Trade Guidelines",
			Summary:  "Employers must issue written Key Employment Terms (KETs) within 14 days and ensure any non-compete clause protects a legitimate proprietary interest and is reasonable in scope and duration.",
			URL:      "https://sso.agc.gov.sg/Act/EmA1968",
		},
	}
}

const sampleTenancyNonCompliant = `RESIDENTIAL TENANCY AGREEMENT (SINGAPORE)

1. PREMISES AND TERM
The Landlord agrees to let and the Tenant agrees to take the private condominium apartment at 10 Marina Boulevard, Singapore for a fixed term of one (1) month commencing 1 December 2026 and expiring 31 December 2026.

2. RENT AND SECURITY DEPOSIT
The monthly rent shall be S$4,500 payable in advance. Upon signing, the Tenant shall pay a security deposit of S$13,500 (equivalent to three months' rent). The Landlord may forfeit the entire security deposit at its sole discretion for any minor wall scuffs or fair wear and tear.

3. DEFAULT AND RE-ENTRY
If the rent remains unpaid for three (3) days after becoming due, the Landlord may immediately enter the premises without prior notice, change all door locks, disconnect electricity and water supplies, and seize and sell the Tenant's personal belongings on the premises to recover arrears.

4. REPAIRS AND MAINTENANCE
The Tenant shall be solely responsible for all repairs and replacements of any nature and cost throughout the tenancy, including structural defects, plumbing pipes, and replacement of the air-conditioning compressor.

5. PERSONAL DATA
The Tenant consents to the Landlord sharing and selling the Tenant's NRIC/FIN details and contact records to third-party marketing partners.

6. GOVERNING LAW AND DISPUTES
This Agreement shall be governed by the laws of the State of California, USA, and any dispute shall be resolved exclusively by binding arbitration seated in San Francisco.`

const sampleTenancyCompliant = `RESIDENTIAL TENANCY AGREEMENT (SINGAPORE)

1. PREMISES AND TERM
The Landlord lets to the Tenant the private residential apartment at 88 Orchard Boulevard, Singapore for a fixed term of twenty-four (24) months commencing 1 January 2027 and expiring 31 December 2028. Maximum occupancy shall not exceed six (6) unrelated persons in accordance with URA regulations.

2. RENT AND SECURITY DEPOSIT
Monthly rent is S$4,200. The Tenant shall pay a security deposit of S$8,400 (two months' rent), refundable interest-free within fourteen (14) days of vacant possession handover, subject only to itemized deductions for damage beyond fair wear and tear.

3. STAMP DUTY
Stamp duty payable on this Agreement under the Stamp Duties Act 1929 shall be borne by the Tenant and paid to IRAS within fourteen (14) days of execution in Singapore.

4. MINOR REPAIRS
The Tenant shall bear the cost of minor repairs and routine replacement of consumables up to S$150 per item or incident. Structural repairs, concealed plumbing, and major air-conditioning unit replacements shall be borne by the Landlord.

5. DIPLOMATIC CLAUSE
After twelve (12) months of the tenancy, if the Tenant is transferred out of Singapore or ceases employment in Singapore, the Tenant may terminate this Agreement by giving two (2) months' prior written notice or two (2) months' rent in lieu.

6. DEFAULT AND REMEDIES
If rent remains unpaid for fourteen (14) days after formal written demand, the Landlord may pursue remedies strictly in accordance with due legal process under Singapore law and the Distress Act 1934.

7. PERSONAL DATA PROTECTION
The Landlord and estate agents shall collect, use, and disclose the Tenant's personal data solely for tenancy administration and statutory reporting in compliance with the Personal Data Protection Act 2012 (PDPA).

8. GOVERNING LAW
This Agreement is governed by the laws of the Republic of Singapore, and the parties submit to the non-exclusive jurisdiction of the Singapore Courts (including the Small Claims Tribunals where applicable).`

const sampleEmploymentNonCompliant = `EMPLOYMENT AGREEMENT (SINGAPORE)

1. APPOINTMENT AND REMUNERATION
Apex Ventures Pte. Ltd. (the "Company") employs the Employee as Senior Product Analyst starting 1 February 2027. Basic salary shall be S$6,000 per month, paid within thirty (30) days after each calendar month. The Company reserves the right to retroactively reduce basic salary or withhold final salary at its discretion, and to impose a S$500 administrative fine deducted directly from salary for any late attendance.

2. LEAVE AND CPF CONTRIBUTIONS
The Employee is treated as a salaried contractor for statutory benefit purposes; accordingly, the Company shall not make CPF contributions and the Employee waives all entitlement to paid annual leave and paid outpatient or hospitalisation sick leave.

3. TERMINATION AND NOTICE
The Employee must provide three (3) months' prior written notice to resign, whereas the Company may terminate this Agreement at any time by giving three (3) days' notice or by summary dismissal for alleged misconduct without conducting any inquiry.

4. POST-TERMINATION NON-COMPETE
For a period of five (5) years following termination for any reason, the Employee shall not be employed by, consult for, or hold any interest in any technology, finance, or commercial business anywhere in the world.

5. EMPLOYEE PERSONAL DATA
The Employee agrees that the Company may share and monetize the Employee's NRIC number, residential address, and contact records with third-party partner advertisers.`

const samplePDPANonCompliant = `DATA PROCESSING ADDENDUM (SINGAPORE)

1. COLLECTION AND USE OF PERSONAL DATA
CloudScale Vendor Pte. Ltd. ("Processor") processes customer personal data on behalf of Client. In addition to providing the contracted services, Processor is granted a perpetual, irrevocable licence to reuse, profile, and sell all personal data and customer contact records to third-party marketing brokers without obtaining further consent.

2. IDENTITY VERIFICATION
For all newsletter sign-ups and promotional loyalty accounts, Processor shall require users to upload full photocopies of their Singapore NRIC and passport and retain those copies indefinitely in plain-text storage.

3. SECURITY AND RETENTION
Processor provides its systems strictly on an "as-is" basis and disclaims all responsibility for implementing technical or organisational security safeguards. Processor may retain unencrypted personal data indefinitely following termination of the main agreement.

4. CROSS-BORDER DATA TRANSFERS
Processor may freely transfer personal data to any affiliate or sub-processor in any jurisdiction worldwide without prior notice to Client and without entering into comparable data protection contractual clauses.

5. INDIVIDUAL RIGHTS
Processor shall not be obliged to assist Client with any individual access, correction, or consent-withdrawal request, and reserves the right to charge S$2,500 per request.`

const sampleNDANonCompliant = `MUTUAL NON-DISCLOSURE AGREEMENT

1. DEFINITION OF CONFIDENTIAL INFORMATION
"Confidential Information" means all oral, written, visual, or electronic information disclosed by Disclosing Party at any time, including information already in the public domain or independently developed by Receiving Party, with no exclusions whatsoever.

2. USE AND DISCLOSURE RESTRICTIONS
Receiving Party shall not share Confidential Information with any person, and is strictly prohibited from disclosing Confidential Information to its own external legal counsel, auditors, or financial advisers even under obligations of confidentiality.

3. DURATION
All confidentiality obligations under this Agreement shall survive in perpetuity forever, regardless of whether the disclosed commercial information ceases to be secret or becomes publicly known.

4. COMPELLED LEGAL DISCLOSURE
Any disclosure of Confidential Information pursuant to a Singapore court order, subpoena, or MAS regulatory directive shall constitute an automatic material breach of this Agreement entitling Disclosing Party to immediate liquidated damages of S$1,000,000.

5. GOVERNING LAW AND DISPUTES
This Agreement shall be governed exclusively by the laws of the State of Delaware, USA, and all disputes shall be resolved exclusively in the courts of Wilmington, Delaware.`
