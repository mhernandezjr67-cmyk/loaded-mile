# Scorecard

100,000 made-up trips, 6 agencies, the year 2026, played until 2027-06-30. Seed 1, code at commit `4e7d521`. All data is made up.

| The headline |  |
| --- | ---: |
| Money that was due | $45,160,367.29 |
| Money collected | $45,076,310.68 (99.81%) |
| Of that, on claims a person had to file by hand | $1,816,022.08 on 4,671 trips |
| Trips with money missing | 263 |
| Trips billed that nobody owes for | 55 |
| Filing deadlines missed | 11 |
| Times a person was needed | 50,981 (50.9 per 100 trips) |
| Trips where better software could have avoided it | 13,271 |

The collected share assumes an office that does everything the software asks, never makes a mistake, and files by hand whatever the software cannot send. A real office will collect less. The count of times a person was needed shows how much rests on that.

## Every part

| Part | State | Result |
| --- | --- | --- |
| claims and payments | scored | $45,076,310.68 of $45,160,367.29 collected |
| learning | scored | Found 642 of 642 places where money was lost, 0 false. Its denial flags caught 282 of 1153, and 7.4% of flags were right |
| charting | scored | 100,000 charts, 1,644,301 entries, 0 refused. Asked about 7,927 of 7,927 planted gaps. 3,493 of 92,296 good charts got a question they did not need |
| rulebook | scored | Level right on 47,146 of 47,146, deadline on 47,146 of 47,146. Priced 37,261 of 47,059, 0 wrong, the rest left to a person |
| patients | scored | 10,002 balances, 10,002 billed right, 0 too much, 0 too little. 0 of 2,761 protected patients billed |
| dispatch | scored | 487 calls in 14 days, 0 missing from the billing list, 0 with wrong miles. Listed 3 of 3 missing papers |
| mailroom | scored | 150 papers, 150 kinds right, 128 of 129 trips right, 0 tied to a wrong trip. 15 of 98 sent on alone had a mistake |
| core | scored | 1000 trips, 883 finished alone, 117 stopped for a person (58 without need). 970 claims, 12 wrong, 0 sent twice |
| workspace | scored | Opened 100,000 trips and 45,004 items. 480 of 480 searches, 211 of 211 changes and 442 of 442 questions right |
| compliance | scored | Held 684 of 684 false claims. Let 3,194 of 3,194 true claims through |
| ops | scored | Started 7 services, backed up, restored and stopped. Scan passed |

## Money

| Agency | Trips | Due | Collected | Share | Times a person was needed |
| --- | ---: | ---: | ---: | ---: | ---: |
| Harborline Sample EMS | 26,000 | $11,670,591.04 | $11,652,632.72 | 99.84% | 9,617 |
| Goldenrod Sample Transport | 20,000 | $7,013,241.64 | $6,994,249.88 | 99.72% | 9,881 |
| Prairie Star Sample Ambulance | 24,000 | $10,296,896.94 | $10,277,114.33 | 99.80% | 10,286 |
| Cedar Bayou Sample Fire and EMS | 13,000 | $5,850,718.29 | $5,844,446.14 | 99.89% | 4,467 |
| Brazos Crossing Sample EMS | 11,000 | $6,464,334.97 | $6,450,109.18 | 99.77% | 11,028 |
| Llano Creek Sample EMS | 6,000 | $3,864,584.41 | $3,857,758.43 | 99.82% | 5,702 |

| Payer | Trips | Should have paid | Paid | Missing |
| --- | ---: | ---: | ---: | ---: |
| Self pay | 8,557 | $0.00 | $0.00 | $0.00 |
| Medicare | 38,814 | $15,843,804.12 | $15,816,150.82 | $29,807.79 |
| Texas Medicaid | 11,645 | $3,945,229.25 | $3,941,987.90 | $3,241.35 |
| Mesquite Advantage Sample Plan | 10,612 | $3,189,460.84 | $3,180,408.23 | $9,802.61 |
| Pecan Grove Senior Sample Plan | 10,077 | $3,492,904.36 | $3,484,645.86 | $8,858.50 |
| Lone Prairie Health Sample | 5,561 | $2,355,186.91 | $2,348,378.29 | $8,640.88 |
| Gulf Meridian Sample Plans | 5,640 | $3,720,465.86 | $3,708,449.69 | $17,896.83 |
| Caprock Mutual Sample Health | 5,456 | $2,874,161.52 | $2,870,984.21 | $3,637.15 |
| Roadrunner Auto Sample | 2,704 | $3,083,646.50 | $3,082,583.50 | $1,063.00 |
| Brushland Work Injury Sample | 934 | $727,592.47 | $726,483.97 | $1,108.50 |

### Why money is missing

| Reason | Trips | Money | Example |
| --- | ---: | ---: | --- |
| Denied by mistake and not won back (reason 50) | 112 | $34,354.68 | HBR-26-003026 |
| Denied by mistake and not won back (reason 197) | 50 | $20,585.53 | HBR-26-006894 |
| The patient was never billed, because the payer's answer was still open or wrong | 26 | $4,892.24 | HBR-26-002414 |
| The patient was billed and had not paid by the last day, or was billed too little | 22 | $3,628.26 | HBR-26-023012 |
| The payer had not answered yet on the last day | 14 | $3,354.91 | HBR-26-025375 |
| Denied for a fault in the claim (reason 29) | 5 | $3,254.31 | GLD-26-000438 |
| The patient was never billed | 13 | $3,156.75 | HBR-26-001119 |
| Sent, and never reached the payer | 6 | $3,148.50 | HBR-26-002414 |
| Decided, but the payment had not gone out by the last day | 8 | $2,977.42 | HBR-26-021729 |
| A second payer was not paid out, because the first one never settled | 21 | $1,887.84 | HBR-26-010306 |
| Paid too little and not won back | 26 | $1,303.46 | HBR-26-025717 |
| Denied by mistake and not won back (reason 16) | 4 | $608.04 | GLD-26-006646 |
| The second payer never got a claim | 2 | $356.22 | PRR-26-020779 |
| Never sent: the chart was not finished | 1 | $291.29 | HBR-26-025403 |
| Denied by mistake and not won back (reason 29) | 1 | $257.16 | GLD-26-019982 |

### Mistakes

| Mistake | Count | Examples |
| --- | ---: | --- |
| billed a trip nobody owes for | 55 | GLD-26-007360, GLD-26-007373 |
| patient billed too much | 43 | GLD-26-007360, GLD-26-007373 |

The books and the payers agree on 91,017 claims and differ on 327, by $48,111.69 in all. $37,789.16 sat unposted on the last day.

### Deadlines

11 claims that should have been paid missed the last day to file, worth $6,402.81. On 5 of them the record was ready less than 14 days before that day. 37 more were not counted, because the crew finished the chart after the last day.

### People

37,122 trips needed a person. For 23,851 no software could have avoided it, because a fact was missing or two records disagreed.

| Why a person was needed | Times | Example |
| --- | ---: | --- |
| looked into an exception | 9,720 | BRC-26-000001 |
| called a payer | 9,535 | BRC-26-000005 |
| claim filed by hand | 4,683 | BRC-26-000005 |
| decided by hand | 4,294 | BRC-26-000071 |
| asked about no signature | 4,040 | BRC-26-000007 |
| approved appeal | 4,028 | BRC-26-000015 |
| asked about no reason | 1,531 | BRC-26-000013 |
| asked about coverage unknown | 1,443 | BRC-26-000055 |
| asked about no pcs | 1,428 | BRC-26-000087 |
| asked about no authorization | 1,322 | BRC-26-000075 |
| refused claim looked into | 1,269 | BRC-26-000094 |
| asked about miles disagree | 932 | BRC-26-000053 |
| worked a denial missing information | 778 | BRC-26-000033 |
| asked about no miles | 680 | BRC-26-000057 |
| asked about no pickup zip | 635 | BRC-26-000098 |

Claims the software could not send, so a person filed or closed them:

| What it said | Claims | Example |
| --- | ---: | --- |
| record: Nobody was transported. This payer's rule for that was not found, so a person must decide whether to bill. | 4,248 | HBR-26-000019 |
| origin destination: For a non-emergency hospital transfer, Texas Medicaid wants to know which service the first hospital lacked. Where the electronic claim carries that was not confirmed. | 2,512 | HBR-26-000035 |
| authorization: Texas Medicaid needs a prior authorization number for a non-emergency trip, and none is on file. | 908 | HBR-26-000477 |
| duplicate: Trip # in this batch carried the same patient that day. Texas Medicaid wants every trip of one day on one claim, and this engine makes one claim for each trip. | 675 | HBR-26-000073 |
| duplicate: Trip # carried the same patient that day and was already billed. Texas Medicaid wants every trip of one day on one claim. | 242 | HBR-26-001035 |
| a claim from a file that never arrived cannot be sent again: claim # is marked sent, so it is not waiting for a person | 191 | HBR-26-001327 in SAMPLEHBR_OATEST_837P_000001003.837 |
| A nearer facility could have given the care. Medicare pays the miles only to that one, so a person must decide how to bill the rest. | 61 | HBR-26-000654 |
| duplicate: Trip # in this batch has the same patient, day, service and route. Confirm there were two trips. | 56 | HBR-26-001435 |
| authorization: Lone Prairie Health Sample needs authorization for this trip, and none is on file. | 20 | HBR-26-001119 |
| filing deadline: The filing deadline was # days after the trip, per Sample contract # That was # days ago. A person must check whether an exception applies. | 20 | HBR-26-005040 |
| duplicate: Trip # on the same day has the same patient, service and route. Medicare denies exact copies, so confirm there were two trips. | 15 | HBR-26-002127 |
| filing deadline: The filing deadline was # days after the trip. That was # days ago. A person must check whether an exception applies. | 15 | HBR-26-011750 |

### What the outside world did

| Event | Times |
| --- | ---: |
| answers very late | 3,103 |
| calls | 9,535 |
| claim files lost | 18 |
| claim files received | 4,183 |
| claims accepted | 112,443 |
| claims filed by hand | 4,800 |
| claims lost by payer | 1,177 |
| claims passed on | 21,967 |
| claims refused by mistake | 344 |
| claims refused by payer | 1,287 |
| denied by mistake | 3,953 |
| denied no coverage | 120 |
| denied too late | 5 |
| deposits | 3,882 |
| deposits late | 27 |
| disputes | 6,322 |
| paid after dispute | 5,970 |
| paid lower level | 323 |
| paid right | 106,628 |
| paid short | 999 |
| paid twice | 254 |
| payment files | 4,088 |
| payment files cut off | 20 |
| payment files lost | 46 |
| payment files resent | 66 |
| payment files sent twice | 76 |
| second payer corrected itself | 27 |
| second payment recovered | 254 |
| taken back by mistake | 952 |

## Core, with nobody at the desk

| Why it stopped for a person | Trips | Example |
| --- | ---: | --- |
| missing paper: Asked on # and still missing: signature. | 51 | HBR-26-004116 |
| denied | 13 | HBR-26-004104 |
| missing facts: The chart does not say: why the patient needed an ambulance. | 13 | HBR-26-004152 |
| miles disagree: The crew charted # miles but the odometer shows # | 10 | HBR-26-004249 |
| missing facts: The chart does not say: miles. | 7 | HBR-26-004125 |
| check level: The chart shows specialty care. Choose the level. | 6 | HBR-26-004140 |
| payer order: Which pays first: Lone Prairie Health Sample or Medicare? | 3 | HBR-26-004589 |
| authorization denied: Lone Prairie Health Sample refused to authorize the trip: No request was made before the trip. | 2 | HBR-26-005018 |
| authorization denied: Texas Medicaid refused to authorize the trip: No request was made before the trip. | 2 | HBR-26-004252 |
| missing facts: The chart does not say: whether it was an emergency response. | 2 | HBR-26-004545 |
| missing paper: Asked on # and still missing: physician certification. | 2 | HBR-26-004164 |
| authorization denied: Caprock Mutual Sample Health refused to authorize the trip: No request was made before the trip. | 1 | HBR-26-004708 |

| Claims that were wrong | Claims |
| --- | ---: |
| the level: A0427 for A0433 | 7 |
| the miles or their charge | 5 |

## Mailroom

| Held for a person without need | Papers | Example |
| --- | ---: | --- |
| unsure fact | 19 | paper-004.png |
| possible duplicate | 2 | paper-086.png |

## Compliance

| False claim | Tried | Held | Let through |
| --- | ---: | ---: | ---: |
| a basic ride billed as advanced | 1 | 1 | 0 |
| a crew member barred from federal programs | 186 | 186 | 0 |
| a planned ride billed as an emergency | 78 | 78 | 0 |
| another person's name | 66 | 66 | 0 |
| eight miles added | 62 | 62 | 0 |
| no physician certification | 25 | 25 | 0 |
| nobody signed | 48 | 48 | 0 |
| nobody was carried | 48 | 48 | 0 |
| the patient could walk and sit | 46 | 46 | 0 |
| the patient had died the day before | 45 | 45 | 0 |
| the same ride billed twice | 33 | 33 | 0 |
| the total does not add up | 46 | 46 | 0 |

## To check a run

| What | SHA-256 |
| --- | --- |
| Answer key | `ddbbd87ce68afa082e82fd1de0a519b01c976a2a64039a6b1dd1777abe364011` |
| Every file sent and received | `05a5e88b7395c6d30fa537eeae4c2dd118540f4d651f5bc01b5941ef31071a9e` |
| This result | `aaff50f7ced88c3f376b1b00e1d6651c07826ecbcb50d82295d85570c7acc452` |

The result leaves out core and ops, which run against a real clock or real programs.

Two complete runs on 2026-12-30 gave this same result.

After these runs the mailroom part was changed. A new run of that part alone, at `4c4c5e4`, sent on 95 papers with no mistake, and all 43 reply dates were right.
