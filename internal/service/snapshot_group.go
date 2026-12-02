package service

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/go-cryo/cryo/internal/model"
)

// snapshotGroup is the restic snapshot group a job's worker backs up into and forgets in: the --host the
// worker scripts pass, the database, bucket or claim name plus "-backup" (hack/backup/restic-*.sh, the
// BACKUP_HOST of a pvc run). It names neither the job nor its namespace. Empty when the job's block does
// not name it.
//
// shortcut: a psql job reads its database from the credential Secret; a GitOps job whose config leaves
// database empty is not compared. Fix the group itself (a per-job tag, TODO.md) instead of reading Secrets.
func snapshotGroup(job *model.BackupJob) string {
	var name string
	switch {
	case job.Postgres != nil:
		name = job.Postgres.Database
	case job.S3 != nil:
		name = job.S3.Bucket
	case job.PVC != nil:
		name = job.PVC.ClaimName
	}
	if name == "" {
		return ""
	}
	return name + "-backup"
}

// sharedSnapshotGroup is a snapshot group of one repository that several backup jobs write into.
type sharedSnapshotGroup struct {
	repository string
	group      string
	jobs       []string // namespace/name, sorted
}

// key identifies the group and the jobs that share it: a set that changes is a new conflict.
func (g *sharedSnapshotGroup) key() string {
	return g.repository + "\x00" + g.group + "\x00" + strings.Join(g.jobs, ",")
}

// sharedSnapshotGroups finds the snapshot groups that several valid jobs write into in the same
// repository, sorted by repository and group. A job with an invalid config does not run and counts for
// none.
func sharedSnapshotGroups(jobs []*model.BackupJob) []*sharedSnapshotGroup {
	byGroup := map[[2]string][]*model.BackupJob{}
	for _, job := range jobs {
		group := snapshotGroup(job)
		if job.ConfigError != "" || group == "" || job.RepositoryRef == "" {
			continue
		}
		where := [2]string{job.RepositoryRef, group}
		byGroup[where] = append(byGroup[where], job)
	}
	var shared []*sharedSnapshotGroup
	for where, members := range byGroup {
		if len(members) < 2 {
			continue
		}
		group := &sharedSnapshotGroup{repository: where[0], group: where[1]}
		for _, job := range members {
			group.jobs = append(group.jobs, job.Namespace+"/"+job.Name)
		}
		slices.Sort(group.jobs)
		shared = append(shared, group)
	}
	slices.SortFunc(shared, func(first, second *sharedSnapshotGroup) int {
		return cmp.Or(cmp.Compare(first.repository, second.repository), cmp.Compare(first.group, second.group))
	})
	return shared
}

// attachSharedGroupWarnings puts a warning on each job of jobs that is in one of the groups.
func attachSharedGroupWarnings(groups []*sharedSnapshotGroup, jobs []*model.BackupJob) {
	byName := make(map[string]*model.BackupJob, len(jobs))
	for _, job := range jobs {
		byName[job.Namespace+"/"+job.Name] = job
	}
	for _, group := range groups {
		for _, member := range group.jobs {
			if job := byName[member]; job != nil {
				job.Warnings = append(job.Warnings, sharedGroupWarning(group, member))
			}
		}
	}
}

// sharedGroupWarning is the warning of the job self in group.
func sharedGroupWarning(group *sharedSnapshotGroup, self string) model.BackupJobWarning {
	others := slices.DeleteFunc(slices.Clone(group.jobs), func(job string) bool { return job == self })
	return model.BackupJobWarning{
		Code: model.BackupJobWarningSharedSnapshotGroup,
		Message: fmt.Sprintf("shares the restic snapshot group %s of repository %s with %s: each run's retention also prunes "+
			"their snapshots. Use one repository per backup job, or distinct database, bucket or claim names.",
			group.group, group.repository, strings.Join(others, ", ")),
		Jobs: others,
	}
}
