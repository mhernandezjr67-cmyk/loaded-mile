# When something goes wrong

Start with the status page, http://127.0.0.1:7070, or `go run . status`. The logs are in `ops/.run/logs`, one per part. They are already cleaned of private details.

| The alert says | What already happened | What to do |
|---|---|---|
| *X failed and was restarted* | It is working again | Nothing now. If it happens daily, read the part's log |
| *X failed and was restarted*, "it held 4100 MB of memory" | It was ended before it could harm the others | If it comes back, look for the file or request it was working on. A part that needs more for a good reason gets it with `LM_PART_MEMORY_MB` |
| *X keeps failing* or *X is down* | It is tried once a minute. The other parts are fine | Read the last lines of its log. If it began after an update, run `update` with the version shown as "Before that" on the status page |
| *The database is down* | Restarting did not help | Check the disk space first. Then read `postgres/server.log`. If its files are damaged, see "Lost everything" below |
| *Disk space is running low* | Nothing has stopped | Free space or raise `LM_DISK_LIMIT_GB` this week |
| *The disk is almost full* | Old logs, spare backups and the emergency space were cleared | Act today. Look at `ops/.run/aside`, which holds copies set aside by restores and undone updates |
| *The emergency disk space is used up* | Something is still filling the disk, and parts may not be saving | Act now. Find the biggest file and stop whatever writes it. Then delete it |
| *A backup failed* | The older backups are still there | Read the reason on the status page, fix it, then run `backup` |
| *Backups are not reaching their second place* | They are still made on the server, and the copies catch up by themselves | Connect the drive or check the other machine today. A new drive needs an empty file named `loaded-mile-copies.txt` |
| *The outside monitor cannot be reached* | The software is working | Check the internet connection and `LM_ALIVE_URL`. The monitoring service may call you by mistake |
| *A restore test failed* | The live system is fine, but a backup may not be usable | Run `backup`, then `restore-test`. If it fails again, a person has to look the same day |
| *An update was refused* | The live system was never touched | Fix the reason given, then update again |
| *An update was undone* | The old version is running and no data was lost | Fix the new version, then update again |
| *An undone update changed data* | The old version runs with the data from the moment of the switch. What was entered in between is in a database named `..._failed_...` | Compare the two and enter anything missing. Do not delete it first |
| *An update could not be undone* | The parts may be stopped | Act now. Restore the newest backup marked `before-update` |
| *X tried to log something private* | It was hidden, not written | Tell whoever works on that part. It should stop logging it |

## Put a backup back

    go run . backups
    go run . restore 20261218T060000.000Z

It asks you to type `restore`. The parts stop, each backup is checked and restored beside the live data, and only then swapped in. The old data stays, in databases named `..._replaced_...` and in the `aside` folder. Remove them by hand once you are sure.

## Lost everything

1. On a new computer, install Go and PostgreSQL, and clone the repository.
2. Set `LM_BACKUP_DIR` to the second copy of the backups.
3. Bring the private key from where it is kept, and set `LM_BACKUP_KEY_FILE` to it.
4. Run `update` with the version you want, then `restore` with the newest backup.

The *lose-the-computer* drill does exactly this.

## If patient details may have got out

Real patient data is not allowed here yet. On the day it is, do not delete anything. Write down the time and what was seen, take the affected part off the network, and call the privacy officer and the lawyer the same day. The agreements with each agency say how fast they must be told.
