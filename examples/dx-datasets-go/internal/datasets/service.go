package datasets

import (
	"bytes"
	"context"
	stderrors "errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"strings"

	"github.com/google/uuid"

	dxsql "github.com/datakaveri/dx-common-go/platform/database/sql"
	"github.com/datakaveri/dx-common-go/platform/errors"
	"github.com/datakaveri/dx-common-go/platform/filter"
	"github.com/datakaveri/dx-common-go/platform/paging"
	"github.com/datakaveri/dx-common-go/platform/profile/dxaccess"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
	"github.com/datakaveri/dx-common-go/platform/storage"
)

// CreateInput carries the fields needed to register a new draft dataset.
type CreateInput struct {
	Title       string
	Description string
	Category    string
}

// Service owns dataset visibility, organisation isolation, metadata writes,
// and object storage integration. It depends only on SDK interfaces — never on
// pgx or the AWS/MinIO SDK directly.
type Service struct {
	repo  *dxsql.Repo[Dataset]
	tx    dxsql.Manager
	files storage.Store
	log   *slog.Logger
}

// NewService constructs a Service wired to the platform database, transaction
// manager, object store, and logger.
func NewService(db dxsql.DB, tx dxsql.Manager, files storage.Store, log *slog.Logger) *Service {
	return &Service{
		repo:  dxsql.NewRepo[Dataset](db, dxsql.WithTable[Dataset]("datasets")),
		tx:    tx,
		files: files,
		log:   log,
	}
}

// List returns one page of datasets visible to actor, applying validated filter
// and sort parameters from the HTTP list contract.
func (s *Service) List(
	ctx context.Context,
	actor identity.Subject,
	params paging.Params,
	fr filter.Request,
) (paging.Page[Dataset], error) {
	preds, orders, err := ListSchema.Compile(fr, params.Sort)
	if err != nil {
		return paging.Page[Dataset]{}, err
	}
	// Always append the visibility rule so a caller's query filters can narrow
	// results, never widen them to see another organisation's private drafts.
	if vis := visibilityPred(actor); !vis.IsZero() {
		preds = append(preds, vis)
	}
	return s.repo.Where(preds...).Order(orders...).Paged(ctx, params.Request)
}

// Get returns a single dataset if actor is allowed to see it, or 404 NotFound
// when absent or hidden as another organisation's draft (avoiding ID probing).
func (s *Service) Get(ctx context.Context, actor identity.Subject, id string) (Dataset, error) {
	preds := []dxsql.Pred{dxsql.Eq("id", id)}
	if vis := visibilityPred(actor); !vis.IsZero() {
		preds = append(preds, vis)
	}
	return s.repo.Where(preds...).One(ctx)
}

// Create registers a new draft dataset stamped with the caller's verified
// organisation from their DX identity.
func (s *Service) Create(ctx context.Context, actor identity.Subject, in CreateInput) (Dataset, error) {
	title := strings.TrimSpace(in.Title)
	if len(title) < 3 {
		return Dataset{}, errors.Validation("title must be at least 3 characters")
	}
	if !isValidCategory(in.Category) {
		return Dataset{}, errors.Validation("category must be one of mobility, environment, energy, weather")
	}
	if actor.Org == "" {
		return Dataset{}, errors.Forbidden("caller token must carry an organisation_id to register datasets")
	}
	orgName := actor.OrgName
	if orgName == "" {
		orgName = actor.Org
	}

	ds, err := s.repo.Insert(ctx, map[dxsql.Column]any{
		"id":          uuid.NewString(),
		"title":       title,
		"description": strings.TrimSpace(in.Description),
		"category":    in.Category,
		"status":      StatusDraft,
		"org_id":      actor.Org,
		"org_name":    orgName,
		"owner_id":    actor.ID,
	})
	if err != nil {
		return Dataset{}, err
	}

	s.log.InfoContext(ctx, "dataset draft created",
		slog.String("dataset_id", ds.ID),
		slog.String("org_id", ds.OrgID),
		slog.String("category", ds.Category),
	)
	return ds, nil
}

// Publish transitions a draft dataset to "published" so Consumers can discover
// and download it. Only a Provider in the owning organisation (or cos_admin)
// may publish it.
func (s *Service) Publish(ctx context.Context, actor identity.Subject, id string) (Dataset, error) {
	var updated Dataset
	err := s.tx.Do(ctx, func(ctx context.Context) error {
		ds, err := s.repo.Where(dxsql.Eq("id", id)).ForUpdate(false).One(ctx)
		if err != nil {
			return err
		}
		if err := requireOrgOwner(actor, ds); err != nil {
			return err
		}
		if ds.Status == StatusPublished {
			updated = ds
			return nil
		}
		updated, err = s.repo.UpdateByID(ctx, ds.ID, map[dxsql.Column]any{
			"status": StatusPublished,
		})
		return err
	})
	if err != nil {
		return Dataset{}, err
	}

	s.log.InfoContext(ctx, "dataset published",
		slog.String("dataset_id", updated.ID),
		slog.String("org_id", updated.OrgID),
	)
	return updated, nil
}

// UploadFile stores a sample file in object storage (MinIO/S3 or in-memory)
// and records its object key and size in PostgreSQL.
func (s *Service) UploadFile(
	ctx context.Context,
	actor identity.Subject,
	id, fileName, contentType string,
	data []byte,
) (Dataset, error) {
	if len(data) == 0 {
		return Dataset{}, errors.Validation("file body cannot be empty")
	}

	ds, err := s.repo.Get(ctx, id)
	if err != nil {
		return Dataset{}, err
	}
	if err := requireOrgOwner(actor, ds); err != nil {
		return Dataset{}, err
	}

	cleanName := sanitizeFileName(fileName)
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	key := fmt.Sprintf("orgs/%s/datasets/%s/%s", ds.OrgID, ds.ID, cleanName)

	if err := s.files.Put(ctx, key, bytes.NewReader(data), int64(len(data)), contentType); err != nil {
		return Dataset{}, fmt.Errorf("store dataset file: %w", err)
	}

	updated, err := s.repo.UpdateByID(ctx, ds.ID, map[dxsql.Column]any{
		"file_key":          key,
		"file_name":         cleanName,
		"file_content_type": contentType,
		"file_size":         int64(len(data)),
	})
	if err != nil {
		return Dataset{}, err
	}

	s.log.InfoContext(ctx, "dataset file uploaded",
		slog.String("dataset_id", updated.ID),
		slog.String("file_key", key),
		slog.Int("bytes", len(data)),
	)
	return updated, nil
}

// DownloadFile streams the dataset's uploaded file from object storage after
// verifying the caller is allowed to see the dataset.
func (s *Service) DownloadFile(
	ctx context.Context,
	actor identity.Subject,
	id string,
) (io.ReadCloser, storage.Object, string, error) {
	ds, err := s.Get(ctx, actor, id)
	if err != nil {
		return nil, storage.Object{}, "", err
	}
	if ds.FileKey == "" {
		return nil, storage.Object{}, "", errors.NotFound("no sample file uploaded for this dataset")
	}

	r, obj, err := s.files.Get(ctx, ds.FileKey)
	if err != nil {
		if stderrors.Is(err, storage.ErrNotFound) {
			return nil, storage.Object{}, "", errors.NotFound("dataset file missing from storage")
		}
		return nil, storage.Object{}, "", err
	}
	return r, obj, ds.FileName, nil
}

// visibilityPred returns the SQL visibility filter for actor:
//   - cos_admin sees all datasets;
//   - a Provider sees all published datasets plus their own organisation's drafts;
//   - a Consumer sees published datasets only.
func visibilityPred(actor identity.Subject) dxsql.Pred {
	if actor.HasRole(string(dxaccess.RoleCosAdmin)) {
		return dxsql.Pred{}
	}
	if actor.HasRole(string(dxaccess.RoleProvider)) && actor.Org != "" {
		return dxsql.Or(
			dxsql.Eq("status", StatusPublished),
			dxsql.Eq("org_id", actor.Org),
		)
	}
	return dxsql.Eq("status", StatusPublished)
}

func requireOrgOwner(actor identity.Subject, ds Dataset) error {
	if actor.HasRole(string(dxaccess.RoleCosAdmin)) {
		return nil
	}
	if actor.Org == "" || actor.Org != ds.OrgID {
		return errors.Forbidden("only a provider in the owning organisation may modify this dataset")
	}
	return nil
}

func isValidCategory(c string) bool {
	switch c {
	case "mobility", "environment", "energy", "weather":
		return true
	default:
		return false
	}
}

var unsafeFileChars = strings.NewReplacer("\r", "", "\n", "", "\"", "", "\\", "", ";", "", "\x00", "")

func sanitizeFileName(name string) string {
	// path.Base strips directory traversal segments like "../" before building
	// an S3 key, and unsafeFileChars removes CR/LF, quotes, and semicolons so
	// Content-Disposition headers cannot be injected.
	cleaned := unsafeFileChars.Replace(strings.TrimSpace(name))
	base := path.Base(cleaned)
	if base == "" || base == "." || base == "/" {
		return "sample.csv"
	}
	return base
}
