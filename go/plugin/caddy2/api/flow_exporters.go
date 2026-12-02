package api

// GET /api/v1/flow_exporters: the exporters (switches) pfflow got flows from
// (table flow_exporter, pfflow store_events), with the last time the switch
// was seen by PacketFence at all (switch_observability: flows, RADIUS
// accounting, CoA/Disconnect answers).

import (
	"database/sql"
	"encoding/json"
	"net/http"

	"github.com/inverse-inc/go-utils/log"
	"github.com/julienschmidt/httprouter"
)

type flowExporter struct {
	SwitchID   string  `json:"switch_id"`
	FlowType   string  `json:"flow_type"`
	Source     string  `json:"source"`
	Messages   uint64  `json:"messages"`
	Flows      uint64  `json:"flows"`
	Errors     uint64  `json:"errors"`
	FirstSeen  string  `json:"first_seen"`
	LastSeen   string  `json:"last_seen"`
	SwitchSeen *string `json:"switch_seen"`
}

const flowExportersQuery = "SELECT e.switch_id, e.flow_type, e.source, e.messages, e.flows, e.errors, " +
	"DATE_FORMAT(e.first_seen, '%Y-%m-%d %H:%i:%s'), DATE_FORMAT(e.last_seen, '%Y-%m-%d %H:%i:%s'), " +
	"DATE_FORMAT(o.visibility_timestamp, '%Y-%m-%d %H:%i:%s') " +
	"FROM flow_exporter e LEFT JOIN switch_observability o ON o.switch_id = e.switch_id " +
	"ORDER BY e.last_seen DESC, e.switch_id, e.flow_type, e.source LIMIT 1000"

func (h *APIHandler) flowExporters(w http.ResponseWriter, r *http.Request, p httprouter.Params) {
	ctx := r.Context()
	w.Header().Set("Content-Type", "application/json")
	database := h.pluginDB(ctx)
	if database == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(map[string]interface{}{"message": "database unavailable", "status": http.StatusServiceUnavailable})
		return
	}

	rows, err := database.QueryContext(ctx, flowExportersQuery)
	if err != nil {
		log.LoggerWContext(ctx).Error("Unable to read the flow exporters: " + err.Error())
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]interface{}{"message": "unable to read the flow exporters", "status": http.StatusInternalServerError})
		return
	}
	defer rows.Close()

	items := []flowExporter{}
	for rows.Next() {
		var e flowExporter
		var seen sql.NullString
		if err := rows.Scan(&e.SwitchID, &e.FlowType, &e.Source, &e.Messages, &e.Flows, &e.Errors, &e.FirstSeen, &e.LastSeen, &seen); err != nil {
			log.LoggerWContext(ctx).Error("Unable to read a flow exporter: " + err.Error())
			continue
		}

		if seen.Valid {
			e.SwitchSeen = &seen.String
		}

		items = append(items, e)
	}

	json.NewEncoder(w).Encode(map[string]interface{}{"items": items, "status": http.StatusOK})
}
