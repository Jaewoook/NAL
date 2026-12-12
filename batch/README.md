# Batch maintenance scripts

## Volume backups (`backup-volumes.sh` / `restore-volumes.sh`)

Back up and restore named docker volumes through rclone.

### One-time setup

1. Configure an rclone remote (credentials stay in rclone's own config,
   never in this repo):

   ```sh
   rclone config   # e.g. create a remote named `b2`
   ```

2. Export the destination in the backup user's environment:

   ```sh
   export NAL_BACKUP_REMOTE="b2:my-bucket/nal"
   # Optional: space-separated volume names to skip
   export NAL_BACKUP_EXCLUDE="cache_data tmp_data"
   ```

### Usage

```sh
./batch/backup-volumes.sh --dry-run          # list targets, upload nothing
./batch/backup-volumes.sh                    # all named volumes
./batch/backup-volumes.sh llm_open-webui     # selected volumes

./batch/restore-volumes.sh list [volume]     # available backups
./batch/restore-volumes.sh --dry-run volume  # verify archive, touch nothing
./batch/restore-volumes.sh volume [file]     # restore (asks before overwrite)
```

Backups stage in a temp file, pass `gzip -t`, upload, and must match
remote size before the volume is reported as backed up; the script exits
non-zero if any volume fails. Restores download and integrity-check the
archive *before* touching any volume.

### Scheduling (launchd on Axis)

Create `~/Library/LaunchAgents/dev.jaewook.nal.backups.plist`:

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN"
  "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>dev.jaewook.nal.backups</string>
  <key>ProgramArguments</key>
  <array>
    <string>/Users/jaewookahn/repos/NAL/batch/backup-volumes.sh</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>NAL_BACKUP_REMOTE</key><string>b2:my-bucket/nal</string>
    <key>NAL_BACKUP_EXCLUDE</key><string></string>
  </dict>
  <key>StartCalendarInterval</key>
  <dict><key>Hour</key><integer>3</integer><key>Minute</key><integer>0</integer></dict>
  <key>StandardOutPath</key><string>/Users/jaewookahn/Library/Logs/nal-backups.out.log</string>
  <key>StandardErrorPath</key><string>/Users/jaewookahn/Library/Logs/nal-backups.err.log</string>
</dict>
</plist>
```

Load it and verify:

```sh
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/dev.jaewook.nal.backups.plist
launchctl start dev.jaewook.nal.backups
```

### Tests

```sh
python3 -m unittest scripts.tests.test_batch_scripts   # stubbed docker/rclone
```
