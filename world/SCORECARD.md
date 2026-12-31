# Scorecard

100,000 made-up trips, 6 agencies, the year 2026, played until 2027-06-30. Seed 1, code at commit `8489072`. All data is made up.

| The headline |  |
| --- | ---: |
| Money that was due | $46,866,483.16 |
| Money collected | $46,806,814.76 (99.87%) |
| Of that, on claims a person had to file by hand | $147,106.40 on 407 trips |
| Trips with money missing | 185 |
| Trips billed that nobody owes for | 0 |
| Filing deadlines missed | 7 |
| Times a person was needed | 32,669 (32.6 per 100 trips) |
| Trips where better software could have avoided it | 2,930 |

The collected share assumes an office that does everything the software asks, never makes a mistake, and files by hand whatever the software cannot send. A real office will collect less. The count of times a person was needed shows how much rests on that.

## Every part

| Part | State | Result |
| --- | --- | --- |
| claims and payments | scored | $46,806,814.76 of $46,866,483.16 collected |
| learning | scored | Found 622 of 622 places where money was lost, 0 false. It flagged no claim as likely to be denied, because nothing known before sending told denied claims from paid ones |
| charting | scored | 100,000 charts, 1,644,511 entries, 0 refused. Asked about 7,881 of 7,881 planted gaps. 0 of 92,346 good charts got a question they did not need |
| coding | scored | 93,055 charts. Diagnosis right on 91,150, 0 wrong. Level right on 91,842, 11 wrong. Miles right on 92,325, 0 wrong. Places right on 77,463, 6510 wrong. The rest left to a person. 8,790 questions on charts with nothing wrong |
| rulebook | scored | Level right on 38,461 of 38,461, deadline on 38,461 of 38,461. Priced 36,384 of 38,395, 0 wrong, the rest left to a person |
| patients | scored | 10,002 balances, 10,002 billed right, 0 too much, 0 too little. 0 of 2,763 protected patients billed |
| dispatch | scored | 490 calls in 14 days, 0 missing from the billing list, 0 with wrong miles. Listed 7 of 8 missing papers |
| mailroom | scored | 150 papers, 150 kinds right, 126 of 129 trips right, 0 tied to a wrong trip. 0 of 96 sent on alone had a mistake |
| core | scored | 1000 trips, 939 finished alone, 61 stopped for a person (16 without need). 1037 claims, 0 wrong, 0 sent twice |
| workspace | scored | Opened 100,000 trips and 31,150 items. 480 of 480 searches, 211 of 211 changes and 432 of 432 questions right |
| compliance | scored | Held 690 of 690 false claims. Let 3,254 of 3,254 true claims through |
| coverage | scored | Asked real 270 questions about 4,000 patients. Never finished 0, said "nobody" wrongly 0 times, missed a payer 0 times, named a wrong one 0 times. 341 needed a person, 194 of them with a good card |
| gateway | scored | Read 923 bank files. 5,842 of 5,842 payments right to the cent, day and payment number. 0 missing, 0 passed on that no payer sent, 0 of 41 take-backs overlooked, 0 of 21 damaged files used. 21 questions, 0 needless |
| series | scored | 50 dialysis patients of Medicare, 9,104 rides. 9,104 judged right, 0 wrong, 0 on the day the statement was signed. 37 of 37 patients reminded of a statement that runs out |
| facilities | scored | Asked who owes for 17,115 rides. Found 46 of 46 that a nursing home owes for, and named a facility wrongly 0 times. 1 left to a person |
| joined | not run | not asked for |
| ops | scored | Failed: 01:44:30 Restore test passed: 5165 rows in 278 tables and 30 files came back the same, in 3.59s / 01:44:30 Stopping / ops: not working: members Checked 1878 files. No passwords or patient details found. |

## Money

| Agency | Trips | Due | Collected | Share | Times a person was needed |
| --- | ---: | ---: | ---: | ---: | ---: |
| Harborline Sample EMS | 26,000 | $12,089,154.07 | $12,074,387.46 | 99.87% | 7,721 |
| Goldenrod Sample Transport | 20,000 | $7,261,383.36 | $7,249,084.77 | 99.83% | 7,416 |
| Prairie Star Sample Ambulance | 24,000 | $10,708,498.11 | $10,694,000.86 | 99.86% | 7,623 |
| Cedar Bayou Sample Fire and EMS | 13,000 | $6,063,522.66 | $6,056,997.44 | 99.89% | 3,618 |
| Brazos Crossing Sample EMS | 11,000 | $6,700,167.17 | $6,692,937.91 | 99.89% | 3,966 |
| Llano Creek Sample EMS | 6,000 | $4,043,757.79 | $4,039,406.32 | 99.89% | 2,325 |

| Payer | Trips | Should have paid | Paid | Missing |
| --- | ---: | ---: | ---: | ---: |
| Self pay | 8,547 | $0.00 | $0.00 | $0.00 |
| Medicare | 38,729 | $16,826,827.88 | $16,810,412.04 | $18,364.60 |
| Texas Medicaid | 2,378 | $827,790.99 | $827,202.37 | $588.62 |
| Mesquite Advantage Sample Plan | 10,614 | $3,523,612.62 | $3,518,312.70 | $7,049.92 |
| Pecan Grove Senior Sample Plan | 10,030 | $3,713,280.50 | $3,707,471.30 | $6,809.20 |
| Lone Prairie Health Sample | 5,564 | $2,364,124.99 | $2,360,186.97 | $6,160.52 |
| Gulf Meridian Sample Plans | 5,627 | $3,687,597.72 | $3,681,830.13 | $6,276.75 |
| Caprock Mutual Sample Health | 5,419 | $2,824,614.35 | $2,819,271.57 | $8,971.60 |
| Roadrunner Auto Sample | 2,901 | $3,269,756.10 | $3,269,756.10 | $0.00 |
| Brushland Work Injury Sample | 925 | $719,130.32 | $719,130.32 | $0.00 |
| Bayshore Star Sample Plan | 9,266 | $3,123,442.21 | $3,117,995.02 | $5,447.19 |

### Why money is missing

| Reason | Trips | Money | Example |
| --- | ---: | ---: | --- |
| Denied by mistake and not won back (reason 50) | 90 | $31,227.49 | HBR-26-019820 |
| The patient was billed and had not paid by the last day, or was billed too little | 29 | $6,158.32 | HBR-26-021945 |
| Denied by mistake and not won back (reason 197) | 12 | $5,161.46 | HBR-26-021155 |
| The patient was never billed | 14 | $3,879.54 | HBR-26-016942 |
| Decided, but the payment had not gone out by the last day | 12 | $3,874.58 | GLD-26-010556 |
| The payer had not answered yet on the last day | 8 | $2,791.83 | HBR-26-025693 |
| Sent, and never reached the payer | 3 | $2,130.39 | GLD-26-006600 |
| The patient was never billed, because the payer's answer was still open or wrong | 6 | $1,021.38 | GLD-26-000438 |
| Denied for a fault in the claim (reason 22) | 2 | $702.32 | LNC-26-000527 |
| Denied for a fault in the claim (reason 29) | 3 | $688.44 | GLD-26-000438 |
| Never sent: still held when the year closed (claim data) | 1 | $639.36 | HBR-26-024829 |
| Denied by mistake and not won back (reason 16) | 2 | $450.00 | GLD-26-014230 |
| Paid too little and not won back | 6 | $389.78 | HBR-26-010530 |
| Denied by mistake and not won back (reason 29) | 1 | $257.16 | GLD-26-019982 |
| Denied by mistake and not won back (reason 18) | 1 | $176.64 | PRR-26-023480 |
| A second payer was not paid out, because the first one never settled | 1 | $65.60 | GLD-26-019982 |
| The second payer never got a claim | 1 | $54.11 | GLD-26-019476 |

### Mistakes

None.

The books and the payers agree on 91,286 claims and differ on 17, by $9,566.21 in all. -$29.74 sat unposted on the last day.

### Deadlines

7 claims that should have been paid missed the last day to file, worth $2,818.83. On 3 of them the record was ready less than 14 days before that day. 38 more were not counted, because the crew finished the chart after the last day.

### People

26,605 trips needed a person. For 23,675 no software could have avoided it, because a fact was missing or two records disagreed.

| Why a person was needed | Times | Example |
| --- | ---: | --- |
| called a payer | 4,977 | BRC-26-000038 |
| approved appeal | 4,954 | BRC-26-000015 |
| asked about no signature | 3,964 | BRC-26-000007 |
| asked for an emergency code | 2,513 | BRC-26-000017 |
| asked about coverage unknown | 1,447 | BRC-26-000055 |
| asked about no pcs | 1,443 | BRC-26-000077 |
| asked about no reason | 1,442 | BRC-26-000013 |
| asked about no authorization | 1,329 | BRC-26-000383 |
| refused claim looked into | 1,299 | BRC-26-000005 |
| asked about miles disagree | 991 | BRC-26-000046 |
| worked a denial missing information | 829 | BRC-26-000033 |
| mailed a paper claim | 826 | BRC-26-000067 |
| asked about no miles | 733 | BRC-26-000060 |
| asked about no pickup zip | 658 | BRC-26-000098 |
| worked a denial records requested | 498 | BRC-26-000071 |

Claims the software could not send, so a person filed or closed them:

| What it said | Claims | Example |
| --- | ---: | --- |
| duplicate: Trip # in this batch carried the same patient that day. Texas Medicaid wants every trip of one day on one claim, and this engine makes one claim for each trip. | 206 | HBR-26-008630 |
| duplicate: Trip # carried the same patient that day and was already billed on claim # Texas Medicaid wants every trip of one day on one claim. Once it has decided that claim, send it again with both trips (add-trips). | 168 | GLD-26-000680 |
| filing deadline: The filing deadline was # days after the trip. That was # days ago. A person must check whether an exception applies. | 24 | HBR-26-002375 |
| filing deadline: The filing deadline was # days after the trip, per Sample contract # That was # days ago. A person must check whether an exception applies. | 17 | HBR-26-012016 |
| duplicate: Trip # in this batch has the same patient, day, service and route. Confirm there were two trips. | 5 | CDR-26-002049 |
| paper claim: The trip is held: Trip # carried the same patient that day and was already billed on claim # Texas Medicaid wants every trip of one day on one claim. Once it has decided that claim, send it again with both trips (add-trips). | 5 | GLD-26-001831 |
| a corrected claim cannot be sent: The correction says miles tenths is # but today's trip record gives # Put the record right first. | 3 | HBR-26-024658 |
| duplicate: Texas Medicaid wants the trips of this day on one claim, and they do not fit together. Their notes do not fit in the # characters that Texas Medicaid reads. | 2 | GLD-26-000010 |
| refused claim cannot be released: the trip is still held: Trip # on the same day has the same patient, service and route. Medicare denies exact copies, so confirm there were two trips. | 2 | PRR-26-005845, The payer refused the claim before processing it. The reply says the member number is wrong # The records still show the same values, so there is no proof of what is right. |
| a corrected claim cannot be sent: Today's records hold the trip: Claim # for this trip and payer was already sent and is marked accepted. | 1 | GLD-26-009907 |
| a ride found late cannot join the claim of its day: trip # of that day is held: Trip # on the same day has the same patient, service and route. Confirm there were two trips. | 1 | HBR-26-018482 |
| duplicate: Trip # carried the same patient that day and was already billed on claim LMAEZQBFCAZUPR. Texas Medicaid wants every trip of one day on one claim. Once it has decided that claim, send it again with both trips (add-trips). | 1 | BRC-26-008505 |

### What the outside world did

| Event | Times |
| --- | ---: |
| answers very late | 3,171 |
| calls | 4,977 |
| claim files lost | 18 |
| claim files received | 5,218 |
| claims accepted | 112,319 |
| claims filed by hand | 411 |
| claims for a whole day | 40 |
| claims lost by payer | 1,150 |
| claims on paper | 825 |
| claims passed on | 21,877 |
| claims refused by mistake | 349 |
| claims refused by payer | 1,302 |
| denied another payer first | 2 |
| denied by mistake | 4,152 |
| denied no coverage | 102 |
| denied too late | 3 |
| deposits | 3,634 |
| deposits late | 17 |
| deposits of checks | 416 |
| disputes | 6,767 |
| paid after dispute | 6,469 |
| paid lower level | 309 |
| paid right | 106,268 |
| paid short | 1,119 |
| paid twice | 282 |
| payment files | 4,463 |
| payment files cut off | 20 |
| payment files lost | 50 |
| payment files resent | 66 |
| payment files sent twice | 82 |
| refunds | 279 |
| replaced a paid claim | 3 |
| second payer corrected itself | 30 |
| second payment recovered | 3 |
| status questions | 7,338 |
| taken back by mistake | 1,059 |

## Core, with nobody at the desk

| Why it stopped for a person | Trips | Example |
| --- | ---: | --- |
| missing facts: The chart does not say: why the patient needed an ambulance. | 16 | HBR-26-004161 |
| authorization denied: Bayshore Star Sample Plan refused to authorize the trip: No request was made before the trip. | 13 | HBR-26-004198 |
| miles disagree: The crew charted # miles but the odometer shows # Ask them which is right. | 7 | HBR-26-004175 |
| missing facts: The chart does not say: miles. | 6 | HBR-26-004443 |
| check level: The chart shows specialty care. Choose the level. | 4 | HBR-26-004144 |
| miles disagree: A nearer place could have given this care, and Medicare pays the miles only that far. Enter the miles to the nearer one. | 4 | HBR-26-004553 |
| missing facts: The chart does not say: whether it was an emergency response. | 3 | HBR-26-004518 |
| authorization denied: Caprock Mutual Sample Health refused to authorize the trip: No request was made before the trip. | 2 | HBR-26-004708 |
| authorization denied: Medicare refused to authorize the trip: No request was made before the trip. | 2 | HBR-26-004854 |
| missing paper: Asked on # and still need: signature (nobody signed). | 2 | HBR-26-004623 |
| authorization denied: Mesquite Advantage Sample Plan refused to authorize the trip: No request was made before the trip. | 1 | HBR-26-004439 |
| payer order: Which pays first: Lone Prairie Health Sample or Medicare? The chart does not say how big the employer is. With # people or more, Lone Prairie Health Sample pays first. | 1 | HBR-26-004595 |

## Mailroom

| Held for a person without need | Papers | Example |
| --- | ---: | --- |
| unsure fact | 19 | paper-006.png |
| line not matched | 1 | paper-138.png |
| possible duplicate | 1 | paper-058.png |
| unsure match | 1 | paper-134.png |

## Compliance

| False claim | Tried | Held | Let through |
| --- | ---: | ---: | ---: |
| a basic ride billed as advanced | 2 | 2 | 0 |
| a crew member barred from federal programs | 188 | 188 | 0 |
| a planned ride billed as an emergency | 76 | 76 | 0 |
| another person's name | 64 | 64 | 0 |
| eight miles added | 65 | 65 | 0 |
| no physician certification | 30 | 30 | 0 |
| nobody signed | 45 | 45 | 0 |
| nobody was carried | 48 | 48 | 0 |
| the patient could walk and sit | 44 | 44 | 0 |
| the patient had died the day before | 46 | 46 | 0 |
| the same ride billed twice | 33 | 33 | 0 |
| the total does not add up | 49 | 49 | 0 |

## Coverage

| Why a person was needed | Patients | Example |
| --- | ---: | --- |
| number needed, MEDICARE | 185 | HBR-26-000217 |
| details wrong, MEDICARE, and the card was copied wrong | 78 | HBR-26-000241 |
| number needed, MEDICARE, and the card was copied wrong | 35 | HBR-26-001593 |
| card not found, PECANGROVE-MA, and the card was copied wrong | 18 | HBR-26-001593 |
| card not found, BAYSTAR, and the card was copied wrong | 14 | HBR-26-007145 |
| card not found, LONEPRAIRIE, and the card was copied wrong | 9 | HBR-26-000729 |
| card not found, MESQUITE-MA, and the card was copied wrong | 9 | HBR-26-001793 |
| unknown payer | 9 | HBR-26-000209 |
| card not found, CAPROCK, and the card was copied wrong | 5 | HBR-26-014529 |
| card not found, GULFMERIDIAN, and the card was copied wrong | 4 | GLD-26-004249 |
| card not found, TXMEDICAID, and the card was copied wrong | 2 | HBR-26-001249 |
| different person, MEDICARE, and the card was copied wrong | 1 | GLD-26-009081 |

## Bank files

| Why a person was asked | Times |
| --- | ---: |
| a file could not be read | 21 |

## Coding

| Wrong | Charts | Example |
| --- | ---: | --- |
| places: said SN, should be JN | 3,991 | HBR-26-000037 |
| places: said SR, should be JR | 2,519 | HBR-26-000041 |
| level: said A0429, should be A0427 | 11 | HBR-26-022025 |

| Question on a chart with nothing wrong | Times | Example |
| --- | ---: | --- |
| diagnosis: The chart says "Hip injury". Which side is it? | 1,361 | HBR-26-000010 |
| places: Is "Cypress Knee Sample Nursing" a skilled nursing facility or a home that only looks after people? | 1,016 | GLD-26-000006 |
| level: The chart says critical care was given. What care did the patient need that is beyond what a paramedic may do, and who gave it? | 742 | HBR-26-000044 |
| places: Is "Heron Lake Sample Rehab" a skilled nursing facility or a home that only looks after people? | 666 | HBR-26-000004 |
| places: Is "Coastal Prairie Sample Nursing" a skilled nursing facility or a home that only looks after people? | 610 | CDR-26-000006 |
| places: Is "Bluebird Sample Nursing" a skilled nursing facility or a home that only looks after people? | 564 | PRR-26-000049 |
| places: Is "Driftwood Sample Nursing" a skilled nursing facility or a home that only looks after people? | 515 | HBR-26-000002 |
| places: Is "Egret Bend Sample Nursing" a skilled nursing facility or a home that only looks after people? | 453 | GLD-26-000078 |
| places: Is "Sweetgum Sample Care Center" a skilled nursing facility or a home that only looks after people? | 444 | BRC-26-000012 |
| places: Is "Lantana Sample Care Center" a skilled nursing facility or a home that only looks after people? | 438 | GLD-26-000012 |
| places: Is "Post Oak Sample Rehab" a skilled nursing facility or a home that only looks after people? | 410 | PRR-26-000002 |
| places: Is "Willow Slough Sample Care Center" a skilled nursing facility or a home that only looks after people? | 398 | HBR-26-000005 |

## Who owes, the insurance or a facility

| Left to a person, by rule | Rides | Example |
| --- | ---: | --- |
| part a not necessary | 1 | GLD-26-016583 |

## To check a run

| What | SHA-256 |
| --- | --- |
| Answer key | `cb7c33a2f0778d608612cf2eb9c891f81fff9acb7bd8176b8d18eb0c795b90cb` |
| Every file sent and received | `670f9c63f76dd887f50dcd2002544b9659c063f4a1a96ed88a524a88fc272314` |
| This result | `be50c1de11ea04bf65d116867f7cd29062044c50bf79bed4d0233f0f78ce4df4` |

The result leaves out core, joined, ops, which run against a real clock or real programs.
