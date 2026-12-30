# Proof

Written by `ops prove` on 2026-12-30, on linux with 2 processors. Every drill used the real programs, a real PostgreSQL and made-up claims. Run it again with `go run . prove` in this folder.

| What was done | What happened | Result |
|---|---|---|
| Kill every real part in this repository, one after another | Each was killed and came back: app in 1.52s, charting in 1.16s, core-pretend-payers in 360ms, core in 450ms, dispatch in 360ms, patients in 450ms, workspace in 1.97s. Their 127 tables and 4 separate file(s) were then backed up and restored on an empty server with nothing different. | Passed |
| Kill a part while claims are being entered | It was working again after 360ms and a person was told. All 542 claims saved before, during and after were there once. | Passed |
| Freeze a part so it runs but does not answer | The watchdog noticed that it stopped answering and replaced it in 9.44s. | Passed |
| Kill the background worker | It was working again after 1.75s and a person was told. | Passed |
| Crash the same part again and again | After 5 crashes it raised a critical alert, slowed its retries and kept the other part running. Once the crashing stopped it came back by itself and sent an all-clear. | Passed |
| Kill PostgreSQL without warning while claims are being entered | Claims were being saved again after 1.32s and a person was told. All 438 saved claims were there once, including those saved just before the kill. | Passed |
| Kill the watchdog itself, then start it again | Its parts stopped with it, so none ran unwatched. Starting it again took 2.18s with the data intact. On a server the system starts it again by itself. | Passed |
| Fill the disk to its limit | Wrote 498 MB of junk to fill a real 600 MB disk, and the filler kept grabbing room for 3 more seconds. A person was told, older backups and emergency space were cleared, and updates were refused. Saving can pause while a disk is truly full; 2.56s after the filler stopped, 20 more claims had been saved with no help from anyone. After the junk was removed it sent an all-clear and set the space aside again. All 686 saved claims were there once. | Passed |
| Back up during work, destroy the data, restore it | The backup first passed a restore on an empty server, with every row compared. Then the claims table was dropped and a file scribbled over. The restore brought back all 100218 claims, the file and the uneditable audit record in 1.79s. The damaged data was set aside, not deleted. | Passed |
| Damage a backup, and try the wrong key | One changed bit was caught and a person was told. Restoring it was refused and the live data was untouched. The wrong key opened nothing. Once repaired, the backup passed. | Passed |
| Install a good new version while claims are being entered | It was backed up, tried on a copy of the data, then switched. The parts were stopped for 1.564s. All 4155 claims saved around it were there once. | Passed |
| Install versions that crash, do not build, or break their tables | All three were refused before the live system was touched. The running part was never restarted, and 1285 claims were saved meanwhile without one retry. | Passed |
| Install a version that passes its trial and fails once live | One version crashed and one began answering with errors. Both were undone without anyone acting, and a person was told. All 6661 claims were kept, including those entered while the bad versions ran. | Passed |
| Install a version whose table change the old version cannot use, and that then fails | The old version could not read the changed tables, so the copy frozen at the switch went back. All 128 earlier claims were there. The changed data was set aside, and a person was told to compare it. | Passed |
| Make a part log a password and a patient, and put a secret in an update | The password, name, birth date and Medicare number never reached the logs or the alerts, while the trip number stayed readable. A person was told which part did it. The update that held a cloud key was refused. | Passed |

The timings come from settings made for testing, which check parts four times a second. With the normal settings a crash is still noticed at once, and a frozen part after about 6 seconds.
