package contacts

import (
	"backend/database"
	"backend/server/util"
	"encoding/json"
	"net/http"
)

// FavoriteContactRequest is the optional body of the favorite toggle endpoint.
// When omitted the stored favorite state is simply flipped.
type FavoriteContactRequest struct {
	IsFavorite *bool `json:"is_favorite"`
}

// FavoriteContactResponse is returned by the favorite toggle endpoint.
type FavoriteContactResponse struct {
	ContactToken string `json:"contact_token"`
	IsFavorite   bool   `json:"is_favorite"`
}

// Favorite Contact
// @Summary Toggle or set the favorite state of a contact
// @Description Marks the contact identified by contact_token as favorite (or removes it). Without a body the current state is toggled; with {"is_favorite": bool} the state is set explicitly. ci#1643
// @Tags contacts
// @Accept json
// @Produce json
// @Security SessionAuth
// @Param contact_token path string true "Contact token"
// @Param body body contacts.FavoriteContactRequest false "Optional explicit favorite state"
// @Success 200 {object} contacts.FavoriteContactResponse
// @Failure 400 {string} string "Invalid request"
// @Failure 404 {string} string "Contact not found"
// @Failure 500 {string} string "Internal server error"
// @Router /api/v1/contacts/{contact_token}/favorite [post]
func (h *ContactsHander) FavoriteContact(w http.ResponseWriter, r *http.Request) {
	DB, user, err := util.GetDBAndUser(r)
	if err != nil {
		http.Error(w, "Unable to get database", http.StatusBadRequest)
		return
	}

	token := r.PathValue("contact_token")
	if token == "" {
		http.Error(w, "Contact token is required", http.StatusBadRequest)
		return
	}

	var contact database.Contact
	if err := DB.
		Where("contact_token = ? AND owning_user_id = ?", token, user.ID).
		First(&contact).Error; err != nil {
		http.Error(w, "Contact not found", http.StatusNotFound)
		return
	}

	// An explicit body sets the state; an empty body toggles it.
	desired := !contact.IsFavorite
	if r.Body != nil {
		var req FavoriteContactRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err == nil && req.IsFavorite != nil {
			desired = *req.IsFavorite
		}
	}

	if contact.IsFavorite != desired {
		if err := DB.Model(&database.Contact{}).
			Where("id = ?", contact.ID).
			Update("is_favorite", desired).Error; err != nil {
			http.Error(w, "Unable to update contact", http.StatusInternalServerError)
			return
		}
		contact.IsFavorite = desired
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(FavoriteContactResponse{
		ContactToken: contact.ContactToken,
		IsFavorite:   contact.IsFavorite,
	})
}
