package datasets

import (
	"context"
	"io"
	"net/http"

	"github.com/datakaveri/dx-common-go/platform/audit"
	"github.com/datakaveri/dx-common-go/platform/filter"
	httpx "github.com/datakaveri/dx-common-go/platform/http"
	"github.com/datakaveri/dx-common-go/platform/paging"
	"github.com/datakaveri/dx-common-go/platform/profile/dxaccess"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
)

// Handler exposes the DX Dataset Vault HTTP endpoints under /dx/v1.
type Handler struct {
	svc *Service
}

// NewHandler creates an HTTP handler backed by svc.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// Routes declares every endpoint with its DX role gate and OpenAPI operationId.
// Keeping OpID and Roles in sync with openapi.yaml is enforced by AssertNoDrift.
func (h *Handler) Routes() []httpx.RouteSet {
	readRoles := []string{
		string(dxaccess.RoleProvider),
		string(dxaccess.RoleConsumer),
		string(dxaccess.RoleCosAdmin),
	}
	writeRoles := []string{
		string(dxaccess.RoleProvider),
		string(dxaccess.RoleCosAdmin),
	}

	urns := httpx.WithURNs("datasets")

	return []httpx.RouteSet{
		httpx.Routes("/datasets",
			httpx.GET("", httpx.Handle(h.list, urns), httpx.Roles(readRoles...), httpx.OpID("listDatasets")),
			httpx.POST("", httpx.Handle(h.create, urns), httpx.Roles(writeRoles...), httpx.OpID("createDataset")),
			httpx.GET("/{id}", httpx.Handle(h.get, urns), httpx.Roles(readRoles...), httpx.OpID("getDataset")),
			httpx.POST("/{id}/publish", httpx.Handle(h.publish, urns), httpx.Roles(writeRoles...), httpx.OpID("publishDataset")),
			httpx.PUT("/{id}/file", httpx.Handle(h.uploadFile, urns), httpx.Roles(writeRoles...), httpx.OpID("uploadDatasetFile")),
			httpx.GET("/{id}/file", httpx.HandleRaw(h.downloadFile, urns), httpx.Roles(readRoles...), httpx.Streaming(), httpx.OpID("downloadDatasetFile")),
		),
	}
}

// listRequest implements httpx.ListContract so page, size, sort, and filters
// are parsed and strictly validated automatically before the handler runs.
type listRequest struct {
	httpx.Actor
	params paging.Params
	filter filter.Request
}

func (*listRequest) FilterSpec() *filter.Spec { return &ListFilterSpec }

func (r *listRequest) SetList(p paging.Params, f filter.Request) {
	r.params = p
	r.filter = f
}

func (h *Handler) list(ctx context.Context, in listRequest) (paging.Page[Dataset], error) {
	return h.svc.List(ctx, in.Subject, in.params, in.filter)
}

type getRequest struct {
	httpx.Actor
	DatasetID string `path:"id"`
}

func (h *Handler) get(ctx context.Context, in getRequest) (Dataset, error) {
	return h.svc.Get(ctx, in.Subject, in.DatasetID)
}

type createRequest struct {
	httpx.Actor
	Title       string `json:"title"`
	Description string `json:"description"`
	Category    string `json:"category"`
}

func (h *Handler) create(ctx context.Context, in createRequest) (httpx.Created[Dataset], error) {
	ds, err := h.svc.Create(ctx, in.Subject, CreateInput{
		Title:       in.Title,
		Description: in.Description,
		Category:    in.Category,
	})
	if err != nil {
		return httpx.Created[Dataset]{}, err
	}
	// Mark the audit record so audit.Middleware publishes a user_activity_audit_log
	// event once the 201 response is written.
	audit.SetAction(ctx, "CREATE_DATASET")
	return httpx.Created[Dataset]{Value: ds}, nil
}

func (h *Handler) publish(ctx context.Context, in getRequest) (Dataset, error) {
	ds, err := h.svc.Publish(ctx, in.Subject, in.DatasetID)
	if err != nil {
		return Dataset{}, err
	}
	audit.SetAction(ctx, "PUBLISH_DATASET")
	return ds, nil
}

// uploadRequest implements httpx.Binder because file uploads carry a raw binary
// or CSV body rather than JSON.
type uploadRequest struct {
	Actor       httpx.Actor
	DatasetID   string
	FileName    string
	ContentType string
	Body        []byte
}

func (u *uploadRequest) Bind(r *http.Request) error {
	sub, err := identity.Require(r.Context())
	if err != nil {
		return err
	}
	body, err := io.ReadAll(httpx.BodyReader(r))
	if err != nil {
		return err
	}
	u.Actor = httpx.Actor{Subject: sub}
	u.DatasetID = httpx.PathValue(r, "id")
	u.FileName = r.Header.Get("X-File-Name")
	u.ContentType = r.Header.Get("Content-Type")
	u.Body = body
	return nil
}

func (h *Handler) uploadFile(ctx context.Context, in uploadRequest) (Dataset, error) {
	ds, err := h.svc.UploadFile(ctx, in.Actor.Subject, in.DatasetID, in.FileName, in.ContentType, in.Body)
	if err != nil {
		return Dataset{}, err
	}
	audit.SetAction(ctx, "UPLOAD_DATASET_FILE")
	return ds, nil
}

func (h *Handler) downloadFile(ctx context.Context, in getRequest) (httpx.Response, error) {
	reader, obj, fileName, err := h.svc.DownloadFile(ctx, in.Subject, in.DatasetID)
	if err != nil {
		return nil, err
	}
	audit.SetAction(ctx, "DOWNLOAD_DATASET_FILE")
	return httpx.ResponseFunc(func(w http.ResponseWriter, r *http.Request) error {
		w.Header().Set("Content-Disposition", "attachment; filename=\""+sanitizeFileName(fileName)+"\"")
		return httpx.Blob(obj.ContentType, obj.Size, reader).Write(w, r)
	}), nil
}
