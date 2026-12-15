package control

import "net/http"

func (s *Server) workerRuntimeHyperdrive(w http.ResponseWriter, r *http.Request) {
	pool, allowed := s.workerRuntimeServingPool(r)
	if !allowed || (pool.PublicEgress != "direct" && pool.PrivateEgress != "direct") {
		s.writeError(w, r, forbidden())
		return
	}
	bindings, err := s.workerApplication(nil).HyperdriveConnectionStrings(r.Context(), r.PathValue("version"), pool.ID)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.json(w, 200, bindings)
}
