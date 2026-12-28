package api

import (
	"github.com/go-chi/chi/v5"
	"net/http"
)

func (s *server) registerAccess(r chi.Router) {
	r.Post("/users/batch", s.createUsers)
	r.Get("/access-groups", s.listAccessGroups)
	r.Post("/access-groups", s.saveAccessGroup)
	r.Put("/access-groups/{id}", s.saveAccessGroup)
	r.Delete("/access-groups/{id}", s.deleteAccessGroup)
	r.Post("/access-groups/{id}/members", s.changeAccessMembers)
}
func (s *server) createUsers(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Names []string     `json:"names"`
		User  userInputDTO `json:"user"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	users, err := s.Users.CreateBatch(r.Context(), adminFrom(r.Context()).ID, in.Names, in.User.toInput())
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	type created struct {
		ID              int64  `json:"id"`
		Name            string `json:"name"`
		SubscriptionURL string `json:"subscriptionUrl"`
	}
	out := make([]created, 0, len(users))
	for _, u := range users {
		out = append(out, created{u.ID, u.Name, s.SubBaseURL + u.SubToken})
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, out)
}
func (s *server) listAccessGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := s.Store.AccessGroups(r.Context())
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, groups)
}
func (s *server) saveAccessGroup(w http.ResponseWriter, r *http.Request) {
	var id int64
	status := http.StatusCreated
	if r.Method == http.MethodPut {
		var ok bool
		if id, ok = pathID(w, r); !ok {
			return
		}
		status = http.StatusOK
	}
	var in struct {
		Name       string  `json:"name"`
		InboundIDs []int64 `json:"inboundIds"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	group, err := s.Users.SaveGroup(r.Context(), adminFrom(r.Context()).ID, id, in.Name, in.InboundIDs)
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	writeJSON(w, status, group)
}
func (s *server) deleteAccessGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.Users.DeleteGroup(r.Context(), adminFrom(r.Context()).ID, id); err != nil {
		s.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
func (s *server) changeAccessMembers(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		UserIDs []int64 `json:"userIds"`
		Action  string  `json:"action"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if err := s.Users.ChangeMembers(r.Context(), adminFrom(r.Context()).ID, id, in.UserIDs, in.Action); err != nil {
		s.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
