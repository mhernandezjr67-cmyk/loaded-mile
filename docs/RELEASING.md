# Making a new version

1. In `dist/index.html`, add an entry at the top of the `releases` list: version, date, and what changed in plain words. That one entry sets the version in the menu, in Windows and in the update.
2. Merge to `main`. The **Windows app** job builds it, opens it, clicks through it and tests a real update. If that passes, the web demo is updated too.
3. In GitHub, open **Actions > Release > Run workflow**. Leave **publish** unticked to get the signed files without putting anything online. Tick it to publish.

Always use a new version number. Copies ignore the same or an older number.

## Set up once

Nothing is published and the app does not look online until all of this is done.

1. Choose the host. See [HOSTING-AND-SIGNING.md](HOSTING-AND-SIGNING.md).
2. Make the signing key **on your own computer, outside this folder**:

       go run ./tools/release keygen -private C:\Keys\loaded-mile-update.key

   It prints the public key. Put that and the host's address in `updates.json`.
3. In GitHub, **Settings > Secrets and variables > Actions**, add the secrets `UPDATE_SIGNING_KEY` (the contents of the key file), `CLOUDFLARE_API_TOKEN` and `CLOUDFLARE_ACCOUNT_ID`, and the variable `PAGES_PROJECT`.
4. Give people this build by hand once. Copies from before 1.1.0 have no updater, and copies made while `updates.json` is empty never look for updates.

**Keep a second copy of the key file somewhere safe.** If it is lost, existing copies can never update again and everyone must download the app by hand. If it is stolen, someone who also controls the host could send out a fake update.

## What the app does

- After the first screen is drawn it asks the host for `latest.json`. It sends no names, no patient data and no identifier, only its version number. The host sees the computer's internet address, as any website does.
- It accepts the answer only if your key signed it, it is for this product, and the version is newer.
- It downloads the program and compares its size and SHA-256 with the signed values. It checks again just before installing.
- It installs only after a click. A copy of the working version does the swap, waits for the new one to draw its first screen, and puts the old one back if that does not happen within two minutes. A version that failed is not offered again by itself.
- With no connection it says so on the What's New screen and nowhere else.

Limits: it cannot update itself while running from inside the zip or from a folder the person may not change, and it says so. An office that reaches the internet only through a proxy set in Windows will look offline to it.
