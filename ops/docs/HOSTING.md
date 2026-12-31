# Hosting plan

Prepared December 30, 2026. Nothing here has been bought, signed or set up. Prices are list prices for US regions, before tax, and they change. Rebuild the total in the provider's own calculator before deciding.

This is a plan, not legal advice. A lawyer who knows HIPAA should read the agreements before any real patient data goes in.

## Recommendation

**Start on AWS, with one server and a managed database that has a standby: about $255 a month.** AWS lists the services this needs as HIPAA eligible, its agreement is accepted online at no charge, and nothing in this software ties you to it. Our programs need no change to move later.

Choose Aptible instead if nobody wants to look after a server. It costs about $550 to $800 a month and does more of the security paperwork for you.

## The choices

| | AWS | Microsoft Azure | Google Cloud | Render | Aptible |
|---|---|---|---|---|---|
| HIPAA agreement (BAA) | Accepted online in AWS Artifact | Part of Microsoft's standard terms, with no separate contract | Accepted online | Signed online, Scale or Enterprise plan | Signed, Production plan |
| About, a month, for our size | **$255** | $375 | $250 to $350 | $200 to $350 | $550 to $800 |
| Who runs the server | You | You | You | Render | Aptible |
| Runs this watchdog as it is | Yes | Yes | Yes | Partly: Render restarts and updates in its own way | Partly |
| Best when | You want low cost and control | The office already runs on Microsoft 365 | You already use Google Cloud | You want the least setup | You want the least security work |

Things to know:

- **No provider makes you HIPAA compliant.** There is no government certificate for this. Each one covers its own part, and the rest is yours.
- **Only the services named in the agreement may hold patient data.** Check the provider's list each time you add one.
- **Render** charges 20 percent on top of usage in a HIPAA workspace, and the change cannot be reversed. It bars patient data from its logs, which is one more reason for the log guard here.
- **Aptible** requires its $499 Production plan before it may hold patient data. Its free Development plan may not.
- **An ordinary office computer** is not a good home for real data. It has no standby, no guarded room, and one stolen, unencrypted machine is usually a reportable breach.

## AWS, item by item

For one billing company with up to about 25 agencies, 10,000 trips a month and 100 GB of data.

| Item | Size | A month | Price from |
|---|---|---|---|
| Server (EC2) | t4g.large, 2 processors, 8 GB | $49 | Price tracker |
| Its disk (EBS) | 100 GB, encrypted | $8 | Estimate |
| Database (RDS PostgreSQL) | db.t4g.medium with a standby in a second building | $94 | Price tracker |
| Database disk | 100 GB, kept twice | $23 | Estimate |
| Load balancer and certificate | One, with public addresses | $30 | Estimate |
| Backups away from the server (S3) | 300 GB, locked against deletion | $8 | Estimate |
| Encryption keys, access records, threat alerts | KMS, CloudTrail, CloudWatch, GuardDuty | $25 | Estimate |
| Outside monitor that calls a phone | One person | $20 | Estimate |
| **Total** | | **about $257** | |

Paying a year ahead for the server and database lowers this by about $50 a month. Growing to around 100 agencies means a larger database and a second server, about $450 to $500 a month.

**Is that server large enough?** Measured on 2 processors with 8 GB, with every part, the database and the test itself on that one computer, and made-up data only:

| Work | Measured |
|---|---|
| Charts taken in and carried to a pretend payer | 214 a second. 10,000 trips a month is one every 4 minutes |
| Crew phones reporting | 1,500 a second. 800 phones that report every 5 seconds need 160, and use a fifth of one processor |
| Mail read from scans | 243 papers in 3 minutes, which keeps both processors busy |
| Memory with 48 programs and the database running | 1.4 GB with nothing to do, 2.9 GB after an hour of attacks by the test |
| Disk for one trip in the billing core | 12 KB, before scans |

So processors are not the limit at this size. Scanned mail is the heaviest work, and scans fill the disk first, at 200 to 500 KB each. How the measuring is done: [stress](../../stress/README.md).

**Cheaper first step, about $110 a month:** the same server with PostgreSQL on it, run by this program, and backups every hour to S3. That is the setup the drills prove. The catch is that if the server is lost, the software is down until someone starts a new one, and up to an hour of work is gone.

Not included: the clearinghouse, mail, texting, card processing, insurance, a lawyer, and a yearly security test by an outside firm.

## Agreements needed before any real patient data

You would be a **business associate**: a company that handles patient data for ambulance agencies. The rules follow the data, so everyone you pass it to needs an agreement as well.

| With | Agreement | Notes |
|---|---|---|
| Each ambulance agency, or the billing company that serves it | Business associate agreement | Sign first. It sets how fast you must report a problem |
| The hosting provider | Business associate agreement | Accept it before the first real record, not after |
| The clearinghouse | Their trading partner and business associate agreements | Usually part of enrollment |
| Payers that need it | Electronic billing enrollment | Per payer and per agency |
| Mail, fax, texting and email companies, if a message shows patient details | Business associate agreement | If they will not sign, send no patient details through them |
| Card processor | Merchant agreement | Keep diagnoses and trip details out of what you send |
| Everyone who works on it | Confidentiality agreement and HIPAA training | Keep the records for six years |
| Any contractor who can see real data | Business associate agreement | Includes programmers |

**Do not need one, as long as no patient data goes there:** GitHub, and the service that delivers alerts. Our alerts carry no patient details. AI tools do need one before they see real data.

Texas has its own medical privacy law (Health and Safety Code, chapter 181). It reaches more companies than HIPAA does and has its own training rule. Ask the lawyer about it.

## Before the first real patient

- [ ] Agreements signed, top of the table to the bottom
- [ ] A written risk analysis. HIPAA already requires it, and it is the first thing an investigator asks for
- [ ] A named privacy and security officer. One person can be both
- [ ] The repository made private. It is public today
- [ ] Two-step sign-in for every person and every account, the hosting account first
- [ ] Encryption switched on for every disk, database and backup
- [ ] The backup private key in two places, neither on the server. A bank box is fine
- [ ] `LM_BACKUP_COPY_DIR` set to storage on another machine, in a separate account, that keeps deleted files. On AWS: an S3 bucket with deletion locked, reached as a folder with Mountpoint for S3 or filled by a scheduled `aws s3 sync`. Neither has been tried yet
- [ ] A sign-in in front of the status page, or reach it only through a private connection
- [ ] An outside monitoring service, with its address in `LM_ALIVE_URL`. The server asks for that address every minute. When it stops, the service calls a person. The watchdog cannot report its own death, and nobody outside can open the status page
- [ ] Each part honors `LM_TRIAL`, so an update being tried can never send a claim
- [ ] Limits switched from test mode to live mode one part at a time, by a person
- [ ] A restore on a new server, timed by a person with a clock
- [ ] An outside security test

## The rules may tighten

HHS has proposed a stricter Security Rule: encryption and two-step sign-in without exceptions, a written plan to restore within 72 hours, scans for weaknesses twice a year and an outside test every year. It is not law. The government moved its target for a final rule to July 2027. This plan already aims at it, because the pieces are cheap to have from the start.

## Setting it up, when you decide to

1. Accept the provider's agreement. Turn on two-step sign-in and the access records.
2. Make the database, private, encrypted, with a standby and 35 days of its own backups. Its administrator needs the `BYPASSRLS` right, because some parts hide each agency's rows. Without it a backup stops with an error.
3. Make the server with an encrypted disk. Install Go and the PostgreSQL tools, plus what the parts need, such as Tesseract for the mailroom.
4. On another computer, run `keygen`. Copy only the `.pub` file to the server.
5. Fill in [ops.env.example](../server/ops.env.example) and install [loadedmile.service](../server/loadedmile.service), so the server starts the watchdog again if it ever stops.
6. Run `update origin/main`, with made-up data.
7. Run `run access first-owner USER_ID EMAIL "NAME"` and open the link it prints. Everybody else is added by that person. On a server no part lets anyone in who did not come through this sign-in.
8. For real addresses, set `LM_SITE` to your domain and point `*.your-domain` at the server. Install [Caddy](https://caddyserver.com), save what `front` prints as `/etc/caddy/Caddyfile`, and start it. It gets the HTTPS certificates and renews them. Only Caddy is open to the outside. With a load balancer in front of the server, that one holds the certificate instead.
9. Run that way for two weeks. Do the drills. Restore on a second server.
10. Only then talk about real data.

## What has not been tried

Tried on one computer: every part behind Caddy, with HTTPS names under a made-up domain. Two made-up people signed in and opened their 37 pages. All worked but three, in two parts (`stress/FINDINGS.md`, 12 and 13). Certificates from a public authority were not part of that.

Everything here was tested on ordinary computers and on GitHub's test machines. A managed cloud database has not been tried, only a local PostgreSQL with the same kind of limited administrator. Sending an alert to a real phone or mailbox has not been tried either. Steps 6 to 9 above are where both get proven, before any real data.

## Sources

- AWS: [HIPAA eligible services](https://aws.amazon.com/compliance/services-in-scope/HIPAA_BAA/) and [HIPAA questions](https://aws.amazon.com/compliance/hipaa-compliance/)
- Microsoft: [Azure and HIPAA](https://learn.microsoft.com/azure/compliance/offerings/offering-hipaa-us)
- Google: [HIPAA on Google Cloud](https://docs.cloud.google.com/docs/security/compliance/hipaa)
- Render: [HIPAA on Render](https://render.com/docs/hipaa-compliance)
- Aptible: [pricing](https://aptible.com/pricing)
- HHS: [sample business associate agreement](https://www.hhs.gov/hipaa/for-professionals/covered-entities/sample-business-associate-agreement-provisions/index.html) and [the proposed Security Rule](https://hhs.gov/hipaa/for-professionals/security/hipaa-security-rule-nprm/factsheet)
- Date of the proposed rule: [Fierce Healthcare](https://www.fiercehealthcare.com/health-tech/feds-push-back-hipaa-security-rule-overhaul-july-2027)
- Prices: [RDS db.t4g.medium](https://sparecores.com/database/aws/db.t4g.medium) at $0.129 an hour with a standby, [EC2 t4g.large](https://www.economize.cloud/resources/aws/pricing/ec2/t4g.large/) at $0.0672 an hour, [Azure D2s v5](https://www.economize.cloud/resources/azure/pricing/virtual-machine/d2sv5/) at $70 and [Azure PostgreSQL D2ds v5](https://www.bytebase.com/dbcost/azure-flexible-server-pricing/) at $130 a month before its standby. These are price trackers, not the providers' own pages. Rows marked "Estimate" and the Google and Render totals are our own working figures and were not checked against a published price.
