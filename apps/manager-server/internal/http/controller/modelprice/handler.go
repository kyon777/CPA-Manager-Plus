package modelprice

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/response"
	modelpricesvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/modelprice"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

type Handler struct {
	App *app.Context
}

func (h *Handler) Handle(w http.ResponseWriter, r *http.Request) {
	if !middleware.AuthorizePanel(w, r, h.App.AdminAuthService) {
		return
	}

	path := strings.TrimRight(r.URL.Path, "/")
	switch {
	case path == "/v0/management/model-prices/runtime-models" && r.Method == http.MethodGet:
		status, err := h.App.ModelPriceService.RuntimeModelPricingStatus(r.Context())
		if err != nil {
			response.Error(w, http.StatusInternalServerError, err)
			return
		}
		response.JSON(w, http.StatusOK, status)
	case path == "/v0/management/model-prices/usage-summary" && r.Method == http.MethodGet:
		summary, err := h.App.ModelPriceService.UsageSummary(r.Context(), h.App.Config.QueryLimit)
		if err != nil {
			response.Error(w, http.StatusInternalServerError, err)
			return
		}
		response.JSON(w, http.StatusOK, summary)
	case path == "/v0/management/model-prices" && r.Method == http.MethodGet:
		book, err := h.App.ModelPriceService.Book(r.Context())
		if err != nil {
			response.Error(w, http.StatusInternalServerError, err)
			return
		}
		response.JSON(w, http.StatusOK, book)
	case path == "/v0/management/model-prices" && r.Method == http.MethodPut:
		var req modelpricesvc.UpdateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			response.Error(w, http.StatusBadRequest, err)
			return
		}
		book, err := h.App.ModelPriceService.SaveBook(r.Context(), req)
		if err != nil {
			response.Error(w, modelPriceMutationStatus(err, http.StatusBadRequest), err)
			return
		}
		response.JSON(w, priceSaveStatus(book.Proposal), book)
	case path == "/v0/management/model-prices/sync" && r.Method == http.MethodPost:
		var req modelpricesvc.SyncRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			response.Error(w, http.StatusBadRequest, err)
			return
		}
		result, err := h.App.ModelPriceService.Sync(r.Context(), req)
		if err != nil {
			response.Error(w, modelPriceMutationStatus(err, response.ModelPriceErrorStatus(err)), err)
			return
		}
		response.JSON(w, priceSaveStatus(result.Proposal), result)
	default:
		response.MethodNotAllowed(w)
	}
}

func priceSaveStatus(p *store.PriceProposal) int {
	if p != nil && p.Status == "pending" {
		return http.StatusAccepted
	}
	return http.StatusOK
}

func modelPriceMutationStatus(err error, fallback int) int {
	if errors.Is(err, store.ErrPriceRevision) {
		return http.StatusConflict
	}
	if errors.Is(err, modelpricesvc.ErrStructureChangeAfterRawDeletion) {
		return http.StatusConflict
	}
	return fallback
}
