# Where to put updates, and how to remove the Windows warning

Prices checked December 30, 2026. Nothing here has been bought or set up.

## Hosting: Cloudflare Pages

The people who use the app need no account anywhere. The app downloads from a plain web address.

| Choice | Cost | For | Against |
|---|---|---|---|
| **Cloudflare Pages** (recommended) | Free | Free address, no domain needed, downloads not metered | 25 MiB limit per file; the app is about 12 MB |
| Cloudflare R2 | Free to 10 GB | No practical size limit | Needs your own domain for real use |
| Second, public GitHub repository for downloads only | Free | No new company to deal with | Your GitHub name is public |
| Microsoft Store | Free to join | Updates and signing included, no warning | Review, public listing, a rebuilt package |

Whoever has the address can download the app, so it must keep to made-up data.

## Windows warning

"Windows protected your PC" appears because the file is unsigned and few people have downloaded it. **Buying a certificate does not make it go away at once.** Since 2024 the expensive EV kind has no shortcut either. A signature shows your name instead of "Unknown publisher", and the warning fades as downloads build up.

| Choice | First year | Each year after | Notes |
|---|---|---|---|
| No signing | $0 | $0 | More info > Run anyway, on the first download |
| **Azure Artifact Signing** (recommended when you buy) | about $120 | about $120 | $9.99 a month, fits GitHub Actions, open to US people and companies after an ID check |
| SSL.com OV with cloud signing | $369 | $369 | Includes $20 a month for 20 signatures |
| SSL.com OV with a USB key | $508 | $129 | USB key does not work with GitHub's computers |
| Certum OV | EUR 209 | EUR 209 | Cloud key included |
| Sectigo OV through a reseller | from about $219 | about the same | Usually a USB key |
| DigiCert OV | about $840 | about $840 | With its USB key |
| Any EV certificate | $349 to $1,272 | varies | No benefit here over OV |
| Microsoft Store | $0 | $0 | The only choice with no warning from day one |

For one or two people, start unsigned: each person clicks through the warning once. Updates the app installs itself do not carry the "from the internet" mark that sets the warning off. Buy Azure Artifact Signing when the app goes to people you cannot phone. The certificate shows a legal name, so decide first whether that is yours or the company's.

Sources: Microsoft, *Code signing options for Windows app developers*; Microsoft, Artifact Signing pricing; costgoat.com code-signing comparison (December 26, 2026); Cloudflare Pages and R2 limits and pricing pages.
