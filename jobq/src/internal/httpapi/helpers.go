package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"

	"arjun118.github.io/jobq/internal/config"
	"arjun118.github.io/jobq/internal/validator"
)

func (s *Server) writeJSON(w http.ResponseWriter, status int, data any, headers http.Header) error {
	js, err := json.Marshal(data)
	if err != nil {
		return err
	}
	js = append(js, '\n')
	maps.Copy(w.Header(), headers)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(js)
	return nil
}

func (s *Server) readJSONAndValidate(w http.ResponseWriter, r *http.Request, cfg *config.Config, dst validator.Validatable) bool {
	defer r.Body.Close()
	decoder := json.NewDecoder(r.Body)
	err := decoder.Decode(dst)
	if err == nil {
		var extra json.RawMessage
		if trailingErr := decoder.Decode(&extra); trailingErr != io.EOF {
			if trailingErr == nil {
				err = errors.New("request must contain one JSON value")
			} else {
				err = trailingErr
			}
		}
	}
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			s.errorResponse(w, r, http.StatusRequestEntityTooLarge, "request body too large")
		} else {
			s.badRequestResponse(w, r, err)
		}
		return false
	}
	v := validator.New()
	dst.Validate(v, cfg)
	if !v.Valid() {
		s.failedValidationResponse(w, r, v.Errors)
		return false
	}

	return true
}
