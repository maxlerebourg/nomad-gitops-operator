package repository

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/memfs"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	gitssh "github.com/go-git/go-git/v5/plumbing/transport/ssh"
	"github.com/go-git/go-git/v5/storage/memory"
	"golang.org/x/crypto/ssh"
)

// Repository is an in-memory git repository.
type Repository struct {
	url         *url.URL
	branch      string
	username    string
	sshkey      string
	password    string
	sshinsecure bool
	worktree    *git.Worktree
}

func New(repositoryURL *url.URL, branch string, username string, sshkey string, password string, sshinsecure bool) *Repository {
	return &Repository{
		url:         repositoryURL,
		branch:      branch,
		username:    username,
		sshkey:      sshkey,
		password:    password,
		sshinsecure: sshinsecure,
	}
}

// Sync clones the repository on the first call and pulls it on subsequent
// calls, then returns its filesystem.
func (r *Repository) Sync(ctx context.Context) (billy.Filesystem, error) {
	if r.worktree == nil {
		worktree, err := r.clone(ctx)
		if err != nil {
			return nil, err
		}
		r.worktree = worktree

		return r.worktree.Filesystem, nil
	}

	err := r.worktree.PullContext(ctx, &git.PullOptions{
		RemoteName:   "origin",
		SingleBranch: true,
		Depth:        1,
	})
	if err != nil && !errors.Is(err, git.NoErrAlreadyUpToDate) {
		return nil, fmt.Errorf("unable to pull repository %s: %w", r.url.Redacted(), err)
	}

	return r.worktree.Filesystem, nil
}

func (r *Repository) clone(ctx context.Context) (*git.Worktree, error) {
	storer := memory.NewStorage()
	fs := memfs.New()
	branchRef := plumbing.NewBranchReferenceName(r.branch)

	cloneOptions := &git.CloneOptions{
		URL:           r.url.String(),
		ReferenceName: branchRef,
		SingleBranch:  true,
		Depth:         1,
		Tags:          git.NoTags,
	}

	if r.sshkey != "" {
		publicKey, err := gitssh.NewPublicKeys(r.username, []byte(r.sshkey), r.password)
		if err != nil {
			return nil, fmt.Errorf("unable to use ssh key for git auth: %w", err)
		}
		if r.sshinsecure {
			publicKey.HostKeyCallback = ssh.InsecureIgnoreHostKey()
		}
		cloneOptions.Auth = publicKey
	}

	repo, err := git.CloneContext(ctx, storer, fs, cloneOptions)
	if err != nil {
		return nil, fmt.Errorf("unable to clone repository %s: %w", r.url.Redacted(), err)
	}

	w, err := repo.Worktree()
	if err != nil {
		return nil, fmt.Errorf("unable to get worktree: %w", err)
	}

	return w, nil
}
