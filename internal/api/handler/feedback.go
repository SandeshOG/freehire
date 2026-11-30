package handler

import (
	"log/slog"
	"strings"

	"github.com/gofiber/fiber/v2"
)

// Site feedback: POST /api/v1/feedback. A plain form (problem, idea, or
// praise) from any visitor, signed in or not — no store exists for it yet, so
// the submission is accepted and logged for the team to read; the contact
// address is accepted but never logged. Hand-written Fiber like /apply/:slug,
// not a contract operation: there is nothing to project back to the caller
// beyond an acknowledgement.
type siteFeedbackHandlers struct{}

func newSiteFeedbackHandlers() *siteFeedbackHandlers { return &siteFeedbackHandlers{} }

func (h *siteFeedbackHandlers) register(api fiber.Router) {
	api.Post("/feedback", h.submit)
}

type siteFeedbackInput struct {
	// Kind is one of problem | idea | praise; anything else reads as problem.
	Kind string `json:"kind"`
	// Message is the feedback itself.
	Message string `json:"message"`
	// Email is optional, for a reply. Accepted, never logged.
	Email string `json:"email"`
	// Page is where the visitor was when they wrote in (the form fills it).
	Page string `json:"page"`
}

func (h *siteFeedbackHandlers) submit(c *fiber.Ctx) error {
	var in siteFeedbackInput
	if err := c.BodyParser(&in); err != nil {
		return fiber.NewError(fiber.StatusBadRequest, "invalid request body")
	}
	in.Kind = strings.ToLower(strings.TrimSpace(in.Kind))
	if in.Kind != "idea" && in.Kind != "praise" {
		in.Kind = "problem"
	}
	in.Message = strings.TrimSpace(in.Message)
	if in.Message == "" {
		return fiber.NewError(fiber.StatusBadRequest, "message is required")
	}
	if len(in.Message) > 2000 {
		return fiber.NewError(fiber.StatusBadRequest, "message is too long")
	}
	in.Email = strings.TrimSpace(in.Email)
	if len(in.Email) > 320 {
		return fiber.NewError(fiber.StatusBadRequest, "email is too long")
	}
	in.Page = strings.TrimSpace(in.Page)
	if len(in.Page) > 500 {
		in.Page = in.Page[:500]
	}
	// No store yet: log + accept. The message is the feedback, so it is logged
	// in full; the email is not — the team reads feedback here, it never
	// becomes a mailing list.
	slog.InfoContext(c.UserContext(), "site feedback received",
		"kind", in.Kind, "page", in.Page, "message", in.Message,
		"has_email", in.Email != "")
	return c.Status(fiber.StatusCreated).JSON(fiber.Map{"ok": true})
}
