package server

import (
	"errors"
	"net/http"
	"os"

	"github.com/flanksource/clicky/entity"
	"github.com/flanksource/clicky/rpc"
	"github.com/flanksource/telltale/internal/otelreceiver"
	"github.com/flanksource/telltale/internal/storage"
)

const storageMount = "/api/v1/storage"
const storageHistoryPath = storageMount + "/{storeId}/history"

func registerStorage(mux *http.ServeMux, dataDir string) {
	service := storage.Service{DataDir: dataDir, ReceiverActive: otelreceiver.Receiving}
	mux.HandleFunc("GET "+storageMount, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		stores, err := service.List(r.Context())
		connectionResponse(w, stores, err, http.StatusOK)
	})
	mux.HandleFunc("GET "+storageHistoryPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		params := r.URL.Query()
		history, err := service.History(r.Context(), storage.HistoryOptions{StoreID: r.PathValue("storeId"), From: params.Get("from"), Until: params.Get("until")})
		switch {
		case errors.Is(err, storage.ErrRange):
			err = entity.NewStatusError(http.StatusBadRequest, "invalid_storage_range", err.Error())
		case errors.Is(err, os.ErrNotExist):
			err = entity.NewStatusError(http.StatusNotFound, "store_not_found", "Record store not found")
		}
		connectionResponse(w, history, err, http.StatusOK)
	})
}

func addStoragePaths(spec *rpc.OpenAPISpec) {
	if spec.Paths == nil {
		spec.Paths = map[string]rpc.OpenAPIPath{}
	}
	list := storageOperation("List record stores and recent activity", &rpc.OpenAPISchema{Type: "array", Items: rpc.SchemaForStruct(storage.Store{})})
	history := storageOperation("Read a record store's activity history", rpc.SchemaForStruct(storage.History{}))
	history.Responses["400"] = rpc.OpenAPIResponse{Description: "Invalid history range"}
	history.Responses["404"] = rpc.OpenAPIResponse{Description: "Store not found"}
	history.Parameters = []rpc.OpenAPIParameter{{Name: "storeId", In: "path", Required: true, Schema: &rpc.OpenAPISchema{Type: "string"}}}
	for _, name := range []string{"from", "until"} {
		history.Parameters = append(history.Parameters, rpc.OpenAPIParameter{Name: name, In: "query", Schema: &rpc.OpenAPISchema{Type: "string", Format: "date-time"}})
	}
	spec.Paths[storageMount] = rpc.OpenAPIPath{"get": list}
	spec.Paths[storageHistoryPath] = rpc.OpenAPIPath{"get": history}
}

func storageOperation(summary string, schema *rpc.OpenAPISchema) rpc.OpenAPIOperation {
	return rpc.OpenAPIOperation{Summary: summary, Tags: []string{"Storage"}, Responses: map[string]rpc.OpenAPIResponse{
		"200": {Description: "Record store statistics", Content: map[string]rpc.OpenAPIMediaType{"application/json": {Schema: schema}}},
		"401": {Description: "API authentication required"},
		"500": {Description: "Storage inspection failed"},
	}}
}
