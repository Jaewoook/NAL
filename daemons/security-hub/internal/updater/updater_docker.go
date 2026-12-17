package updater

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jaewoook/security-hub/internal/fsutil"
	"github.com/jaewoook/security-hub/internal/models"
	"github.com/jaewoook/security-hub/internal/scanner"
)

func (m *Manager) runDockerUpdate(ctx context.Context, taskID string, req UpdateRequest) error {
	svcName, svcKey, ok := splitDockerTarget(req.TargetName)
	if !ok {
		return m.failTask(ctx, taskID, "invalid service name %q", req.TargetName)
	}

	servicesDir := "../../services"
	batchDir := "../../batch"
	deadManTimeout := 60
	var statefulVolumes map[string]string
	if m.cfg != nil {
		if m.cfg.Scanner.ServicesDir != "" {
			servicesDir = m.cfg.Scanner.ServicesDir
		}
		if m.cfg.Updater.BatchDir != "" {
			batchDir = m.cfg.Updater.BatchDir
		}
		if m.cfg.Updater.DeadManTimeoutSeconds > 0 {
			deadManTimeout = m.cfg.Updater.DeadManTimeoutSeconds
		}
		statefulVolumes = m.cfg.Updater.StatefulVolumes
	}

	composeDir := filepath.Join(servicesDir, svcName)
	refs, err := scanner.ParseComposeImageRefs(composeDir)
	if err != nil || len(refs) == 0 {
		return m.failTask(ctx, taskID, "failed to inspect compose service %s: %v", svcName, err)
	}

	ref := refs[0]
	if svcKey != "" {
		matched := false
		for _, r := range refs {
			if r.ServiceKey == svcKey {
				ref = r
				matched = true
				break
			}
		}
		if !matched {
			return m.failTask(ctx, taskID, "service key %q not found in compose service %s", svcKey, svcName)
		}
	}

	targetTag := strings.TrimSpace(req.TargetVersion)
	if targetTag == "" {
		targetTag = ref.Tag
	}
	if !IsValidDockerTag(targetTag) {
		return m.failTask(ctx, taskID, "invalid target image tag %q", targetTag)
	}

	// Step 1: Save Rollback Snapshot
	m.logStep(ctx, taskID, "info", fmt.Sprintf("STEP 1/6: Saving rollback snapshot for %s (%s:%s)...", req.TargetName, ref.ImageRepo, ref.Tag))
	composeBytes, readErr := os.ReadFile(ref.ComposePath)
	if readErr != nil {
		return m.failTask(ctx, taskID, "failed to read compose file for snapshot: %v", readErr)
	}
	envBytes, _ := os.ReadFile(ref.EnvPath)
	prevDigest := m.inspectDigest(ctx, composeDir, ref.ServiceKey, ref.ContainerName, ref.ImageRepo+":"+ref.Tag)

	snap := &models.RollbackSnapshot{
		ID:              fmt.Sprintf("snap-%s-%d", svcName, time.Now().Unix()),
		ServiceName:     req.TargetName,
		ServiceKey:      ref.ServiceKey,
		ImageRepo:       ref.ImageRepo,
		PreviousVersion: ref.Tag,
		PreviousDigest:  prevDigest,
		ComposePath:     ref.ComposePath,
		ComposeBackup:   composeBytes,
		EnvPath:         ref.EnvPath,
		EnvBackup:       envBytes,
		CreatedAt:       time.Now().UTC(),
	}
	if m.store != nil {
		_ = m.store.SaveSnapshot(ctx, snap)
	}
	m.logStep(ctx, taskID, "info", fmt.Sprintf("Snapshot saved: version=%s digest=%s", snap.PreviousVersion, snap.PreviousDigest))

	// Step 2: Optional Pre-Update Volume Backup
	if err := m.runPreUpdateBackup(ctx, taskID, req.RunBackup, batchDir, composeDir, ref.ServiceKey, statefulVolumes[svcName]); err != nil {
		return err
	}

	// Step 3: Pre-pull target image BEFORE stopping running container
	targetImage := ref.ImageRepo + ":" + targetTag
	m.logStep(ctx, taskID, "info", fmt.Sprintf("STEP 3/6: Pre-pulling target image %s before stopping container...", targetImage))
	m.logStep(ctx, taskID, "cmd", fmt.Sprintf("$ docker pull %s", targetImage))
	_, pullErr := m.runLoggedCommand(ctx, taskID, "docker", "pull", targetImage)
	if pullErr != nil {
		return m.failTask(ctx, taskID, "docker pull failed for %s: %v", targetImage, pullErr)
	}

	// Step 4: Surgical Config Update & Container Recreate
	m.logStep(ctx, taskID, "info", fmt.Sprintf("STEP 4/6: Applying tag %s and recreating container...", targetTag))
	if _, _, err := UpdateFileTag(ref.ComposePath, ref.EnvPath, ref.ServiceKey, targetTag); err != nil {
		return m.failTask(ctx, taskID, "failed to update compose tag: %v", err)
	}

	m.logStep(ctx, taskID, "cmd", fmt.Sprintf("$ docker compose --project-directory %s up -d --remove-orphans", composeDir))
	_, upErr := m.runLoggedCommand(ctx, taskID, "docker", "compose", "--project-directory", composeDir, "up", "-d", "--remove-orphans")

	// Step 5: Post-Update Health Verification & 60s Dead-Man's Rollback
	m.logStep(ctx, taskID, "info", fmt.Sprintf("STEP 5/6: Verifying container health (Dead-Man's Rollback armed=%v, timeout=%ds)...", req.EnableDeadMan, deadManTimeout))
	verifyErr := upErr
	if verifyErr == nil {
		verifyErr = m.verifyContainerHealthy(ctx, composeDir, ref.ServiceKey, ref.ContainerName, svcName)
	}

	if verifyErr != nil {
		rbCtx, rbCancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer rbCancel()
		reason := fmt.Sprintf("post-update verification failed: %v", verifyErr)
		m.logStep(rbCtx, taskID, "error", reason)
		if req.EnableDeadMan || m.isCriticalService(svcName) {
			m.logStep(rbCtx, taskID, "info", "Executing Automatic Dead-Man's Rollback to previous snapshot...")
			if rbErr := m.restoreSnapshot(rbCtx, taskID, snap, composeDir); rbErr != nil {
				failMsg := fmt.Sprintf("%s; automatic rollback failed: %v", reason, rbErr)
				m.logStep(rbCtx, taskID, "error", failMsg)
				m.finishTask(rbCtx, taskID, "failed", failMsg)
				if m.alerter != nil {
					_ = m.alerter.NotifyDeadManRollback(rbCtx, req.TargetName, snap.PreviousVersion, targetTag, failMsg)
				}
				return fmt.Errorf("%s", failMsg)
			}
			m.finishTask(rbCtx, taskID, "rolled_back", reason)
			if m.alerter != nil {
				_ = m.alerter.NotifyDeadManRollback(rbCtx, req.TargetName, snap.PreviousVersion, targetTag, reason)
			}
			return fmt.Errorf("update failed and was automatically rolled back: %w", verifyErr)
		}
		m.finishTask(rbCtx, taskID, "failed", reason)
		return verifyErr
	}

	// Step 6: Commit updated compose file to NAL repository using NAL Bot identity
	commitMsg := fmt.Sprintf("chore(services): update %s image to %s", req.TargetName, targetTag)
	m.commitComposeFile(ctx, taskID, "STEP 6/6: ", ref.ComposePath, composeBytes, commitMsg)

	m.logStep(ctx, taskID, "info", fmt.Sprintf("Service %s updated to %s and verified healthy.", req.TargetName, targetTag))
	m.finishTask(ctx, taskID, "succeeded", "")
	return nil
}

var dockerVolumeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

// Use the same project as compose up. Only the target service's named mounts
// are eligible. Never log the resolved Compose model, which can contain secrets.
func (m *Manager) composeBackupVolumes(ctx context.Context, dir, service string) ([]string, error) {
	runner, ok := m.runner.(scanner.OutputCommandRunner)
	if !ok {
		return nil, errors.New("runner cannot read Compose output")
	}
	var buf bytes.Buffer
	if err := runner.RunOutput(ctx, &buf, "docker", "compose", "--project-directory", dir, "config", "--format", "json"); err != nil {
		return nil, fmt.Errorf("resolve Compose volumes for %s: %w", service, err)
	}
	var project struct {
		Services map[string]struct {
			Volumes []struct{ Type, Source string }
		}
		Volumes map[string]struct{ Name string }
	}
	if err := json.Unmarshal(buf.Bytes(), &project); err != nil {
		return nil, errors.New("invalid resolved Compose configuration")
	}
	svc, ok := project.Services[service]
	if !ok {
		return nil, fmt.Errorf("service %q missing from resolved Compose configuration", service)
	}
	var targets []string
	for _, mount := range svc.Volumes {
		if mount.Type != "volume" || mount.Source == "" {
			continue
		}
		name := project.Volumes[mount.Source].Name
		if name == "" {
			return nil, fmt.Errorf("cannot resolve named volume %q", mount.Source)
		}
		targets = append(targets, name)
	}
	return targets, nil
}

func (m *Manager) resolveBackupVolumes(ctx context.Context, dir, service, configured, exclude string) ([]string, error) {
	names := strings.Fields(configured)
	if len(names) == 0 {
		var err error
		names, err = m.composeBackupVolumes(ctx, dir, service)
		if err != nil {
			return nil, err
		}
	}
	skip := make(map[string]bool)
	for _, v := range strings.Fields(exclude) {
		skip[v] = true
	}
	var targets []string
	for _, name := range names {
		if !dockerVolumeName.MatchString(name) {
			return nil, fmt.Errorf("invalid or unresolved volume name %q", name)
		}
		if !skip[name] {
			targets = append(targets, name)
			skip[name] = true
		}
	}
	return targets, nil
}

func verifyGzipTarArchive(path string) (size int64, retErr error) {
	st, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	if st.Size() == 0 {
		return 0, errors.New("archive is empty")
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return 0, fmt.Errorf("invalid gzip header: %w", err)
	}
	defer func() {
		if err := gz.Close(); err != nil {
			size = 0
			retErr = errors.Join(retErr, fmt.Errorf("close gzip reader: %w", err))
		}
	}()
	tr := tar.NewReader(gz)
	hasEntry := false
	for {
		_, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("corrupt tar entry: %w", err)
		}
		hasEntry = true
		if _, err := io.Copy(io.Discard, tr); err != nil {
			return 0, fmt.Errorf("corrupt tar payload: %w", err)
		}
	}
	if !hasEntry {
		return 0, errors.New("archive has no tar entries")
	}
	if _, err := io.Copy(io.Discard, gz); err != nil {
		return 0, fmt.Errorf("corrupt gzip trailer: %w", err)
	}
	return st.Size(), nil
}

func (m *Manager) resolveBackupSettings() (remote, exclude, localDir string) {
	if m.cfg != nil {
		remote = strings.TrimSpace(m.cfg.Updater.BackupRemote)
		exclude = strings.TrimSpace(m.cfg.Updater.BackupExclude)
		localDir = strings.TrimSpace(m.cfg.Updater.BackupLocalDir)
		if localDir == "" && strings.TrimSpace(m.cfg.Database.DataDir) != "" {
			localDir = filepath.Join(strings.TrimSpace(m.cfg.Database.DataDir), "backups")
		}
	}
	if remote == "" {
		remote = strings.TrimSpace(os.Getenv("NAL_BACKUP_REMOTE"))
	}
	if exclude == "" {
		exclude = strings.TrimSpace(os.Getenv("NAL_BACKUP_EXCLUDE"))
	}
	if localDir == "" {
		localDir = filepath.Join("data", "backups")
	}
	return remote, exclude, localDir
}

func (m *Manager) runPreUpdateBackup(ctx context.Context, taskID string, runBackup bool, batchDir, composeDir, service, configured string) error {
	if !runBackup {
		m.logStep(ctx, taskID, "info", "STEP 2/6: Pre-update volume backup skipped.")
		return nil
	}

	// Keep at least a third of the remaining task time for the pull, recreation
	// and health check, even when backing up multiple volumes.
	if deadline, ok := ctx.Deadline(); ok {
		reserve := max(time.Minute, time.Until(deadline)/3)
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-reserve))
		defer cancel()
		if ctx.Err() != nil {
			return m.failTask(ctx, taskID, "insufficient time remaining for pre-update backup")
		}
	}
	backupRemote, backupExclude, backupLocalDir := m.resolveBackupSettings()
	targetVols, err := m.resolveBackupVolumes(ctx, composeDir, service, configured, backupExclude)
	if err != nil {
		return m.failTask(ctx, taskID, "pre-update volume backup failed, aborting update: %v", err)
	}
	// The batch script interprets an empty argument list as every volume on the host.
	if len(targetVols) == 0 {
		m.logStep(ctx, taskID, "info", fmt.Sprintf("STEP 2/6: No eligible named volumes for %s after exclusions. Skipping backup.", service))
		return nil
	}
	if backupRemote != "" {
		backupScript := filepath.Join(batchDir, "backup-volumes.sh")
		extraEnv := map[string]string{
			"NAL_BACKUP_REMOTE": backupRemote,
		}
		if backupExclude != "" {
			extraEnv["NAL_BACKUP_EXCLUDE"] = backupExclude
		}
		backupCtx := scanner.WithCommandEnv(ctx, extraEnv)
		m.logStep(ctx, taskID, "info", fmt.Sprintf("STEP 2/6: Running remote pre-update volume backup for %s...", strings.Join(targetVols, ", ")))
		_, bErr := m.runLoggedCommand(backupCtx, taskID, backupScript, targetVols...)
		if bErr != nil {
			return m.failTask(ctx, taskID, "pre-update volume backup failed, aborting update: %v", bErr)
		}
		return nil
	}

	if err := os.MkdirAll(backupLocalDir, 0700); err != nil {
		return m.failTask(ctx, taskID, "pre-update local volume backup failed to create directory %s: %v", backupLocalDir, err)
	}
	// Never chmod an operator-supplied directory that may be shared.
	info, err := os.Stat(backupLocalDir)
	if err != nil {
		return m.failTask(ctx, taskID, "inspect backup directory: %v", err)
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return m.failTask(ctx, taskID, "backup directory %s must be private (0700)", backupLocalDir)
	}
	absDir, err := filepath.Abs(backupLocalDir)
	if err != nil {
		return m.failTask(ctx, taskID, "pre-update local volume backup failed to resolve directory %s: %v", backupLocalDir, err)
	}
	m.logStep(ctx, taskID, "warn", fmt.Sprintf("STEP 2/6: No backup remote configured. Saving local-only archives in %s. See Security Hub README for restore and cleanup.", absDir))
	for _, vol := range targetVols {
		if err := m.backupLocalVolume(ctx, taskID, absDir, vol); err != nil {
			return m.failTask(ctx, taskID, "pre-update local volume backup failed for %s: %v", vol, err)
		}
	}
	return nil
}

// Stream the archive into a private, daemon-owned file. The helper never
// receives a writable mount of the host backup directory.
func (m *Manager) backupLocalVolume(ctx context.Context, taskID, dir, vol string) (retErr error) {
	runner, ok := m.runner.(scanner.OutputCommandRunner)
	if !ok {
		return errors.New("runner cannot stream volume archives")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if _, err := m.runner.Run(ctx, "docker", "volume", "inspect", vol); err != nil {
		return fmt.Errorf("inspect required volume: %w", err)
	}
	f, err := os.CreateTemp(dir, "."+vol+"_*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		if retErr == nil {
			return // The verified archive has already been renamed.
		}
		if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
			retErr = errors.Join(retErr, fmt.Errorf("remove unfinished archive: %w", err))
		}
	}()
	args := []string{"run", "--rm", "-v", vol + ":/volume:ro", "alpine:3.23", "tar", "czf", "-", "-C", "/volume", "."}
	m.logStep(ctx, taskID, "cmd", "$ docker "+strings.Join(args, " "))
	runErr := runner.RunOutput(ctx, f, "docker", args...)
	closeErr := f.Close()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if runErr != nil {
		return fmt.Errorf("archive command: %w", runErr)
	}
	if closeErr != nil {
		return closeErr
	}
	size, err := verifyGzipTarArchive(tmp)
	if err != nil {
		return fmt.Errorf("integrity check failed: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	finalPath := filepath.Join(dir, fmt.Sprintf("%s_%s.tar.gz", vol, time.Now().UTC().Format("20060102-150405.000000000")))
	if err := os.Rename(tmp, finalPath); err != nil {
		return err
	}
	m.logStep(ctx, taskID, "info", fmt.Sprintf("Verified local volume backup: %s (%d bytes)", finalPath, size))
	return nil
}

func (m *Manager) RollbackService(ctx context.Context, serviceName, triggeredBy string) (*models.Task, error) {
	return m.RollbackServiceOnNode(ctx, "", serviceName, triggeredBy)
}

func (m *Manager) rollbackLocalService(execCtx context.Context, localNode, svcDirName, serviceName, triggeredBy string) (*models.Task, error) {
	snap, err := m.store.GetLatestSnapshot(execCtx, serviceName)
	if err != nil {
		return nil, err
	}
	task, err := m.store.CreateTask(execCtx, &models.Task{
		Node:        localNode,
		TaskType:    "docker_rollback",
		TargetType:  "docker",
		TargetName:  serviceName,
		FromVersion: "current",
		ToVersion:   snap.PreviousVersion,
		TriggeredBy: triggeredBy,
		Status:      "running",
	})
	if err != nil {
		return nil, err
	}

	servicesDir := "../../services"
	if m.cfg != nil && m.cfg.Scanner.ServicesDir != "" {
		servicesDir = m.cfg.Scanner.ServicesDir
	}
	composeDir := filepath.Join(servicesDir, svcDirName)

	var preRollbackBytes []byte
	if snap.ComposePath != "" {
		preRollbackBytes, _ = os.ReadFile(snap.ComposePath)
	}
	if err := m.restoreSnapshot(execCtx, task.ID, snap, composeDir); err != nil {
		m.finishTask(execCtx, task.ID, "failed", err.Error())
		return task, err
	}
	if snap.ComposePath != "" {
		commitMsg := fmt.Sprintf("revert(services): roll back %s image to %s", serviceName, snap.PreviousVersion)
		m.commitComposeFile(execCtx, task.ID, "", snap.ComposePath, preRollbackBytes, commitMsg)
	}
	m.finishTask(execCtx, task.ID, "succeeded", "")
	return task, nil
}

func (m *Manager) isCriticalService(svcName string) bool {
	if m.cfg == nil {
		return false
	}
	for _, c := range m.cfg.Updater.CriticalServices {
		if c == svcName {
			return true
		}
	}
	return false
}

func existingFilePerm(path string, fallback os.FileMode) os.FileMode {
	if st, err := os.Stat(path); err == nil && st.Mode().Perm() != 0 {
		return st.Mode().Perm()
	}
	return fallback
}

func (m *Manager) restoreSnapshot(ctx context.Context, taskID string, snap *models.RollbackSnapshot, composeDir string) error {
	if len(snap.ComposeBackup) > 0 && snap.ComposePath != "" {
		perm := existingFilePerm(snap.ComposePath, 0644)
		if err := fsutil.WriteFileAtomic(snap.ComposePath, snap.ComposeBackup, perm); err != nil {
			return fmt.Errorf("failed to restore compose file %s: %w", snap.ComposePath, err)
		}
	}
	if len(snap.EnvBackup) > 0 && snap.EnvPath != "" {
		perm := existingFilePerm(snap.EnvPath, 0600)
		if err := fsutil.WriteFileAtomic(snap.EnvPath, snap.EnvBackup, perm); err != nil {
			return fmt.Errorf("failed to restore env file %s: %w", snap.EnvPath, err)
		}
	}
	if snap.PreviousDigest != "" && snap.ImageRepo != "" && snap.PreviousVersion != "" {
		src := fmt.Sprintf("%s@%s", snap.ImageRepo, snap.PreviousDigest)
		dst := fmt.Sprintf("%s:%s", snap.ImageRepo, snap.PreviousVersion)
		m.logStep(ctx, taskID, "cmd", fmt.Sprintf("$ docker tag %s %s", src, dst))
		if tagOut, tagErr := m.runner.Run(ctx, "docker", "tag", src, dst); tagErr != nil {
			m.logStep(ctx, taskID, "warn", fmt.Sprintf("docker tag warning (continuing compose restore): %v %s", tagErr, strings.TrimSpace(string(tagOut))))
		}
	}
	m.logStep(ctx, taskID, "cmd", fmt.Sprintf("$ docker compose --project-directory %s up -d --remove-orphans", composeDir))
	_, err := m.runLoggedCommand(ctx, taskID, "docker", "compose", "--project-directory", composeDir, "up", "-d", "--remove-orphans")
	return err
}
