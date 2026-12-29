package customers

import (
	"fmt"
	"io"
	"strconv"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type Handler struct {
	service *Service
}

func NewCustomerHandler(service *Service) *Handler {
	return &Handler{service: service}
}

func parseBusinessID(c fiber.Ctx) (uuid.UUID, error) {
	if id, ok := c.Locals("business_id").(uuid.UUID); ok && id != uuid.Nil {
		return id, nil
	}
	idStr := c.Params("businessId")
	if idStr == "" {
		idStr = c.Params("businessID")
	}
	id, err := uuid.Parse(idStr)
	if err != nil {
		return uuid.Nil, apperrors.Invalid(fmt.Errorf("invalid business_id"))
	}
	return id, nil
}

// --- Customer Endpoints ---

func (h *Handler) CreateCustomer(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	var dto CreateCustomerDTO
	if err := c.Bind().JSON(&dto); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid request body: %w", err))
	}

	customer, err := h.service.CreateCustomer(c.Context(), businessID, dto)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(customer)
}

func (h *Handler) ListCustomers(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	limit, _ := strconv.Atoi(c.Query("limit", "10"))
	offset, _ := strconv.Atoi(c.Query("offset", "0"))

	customers, total, err := h.service.ListCustomers(c.Context(), businessID, limit, offset, c.Query("search"))
	if err != nil {
		return err
	}

	return c.JSON(fiber.Map{
		"items":  customers,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}

func (h *Handler) GetCustomer(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	customerID, err := uuid.Parse(c.Params("customerId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid customer_id"))
	}

	customer, err := h.service.GetCustomer(c.Context(), businessID, customerID)
	if err != nil {
		return err
	}
	return c.JSON(customer)
}

func (h *Handler) UpdateCustomer(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	customerID, err := uuid.Parse(c.Params("customerId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid customer_id"))
	}

	var dto UpdateCustomerDTO
	if err := c.Bind().JSON(&dto); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid request body: %w", err))
	}

	customer, err := h.service.UpdateCustomer(c.Context(), businessID, customerID, dto)
	if err != nil {
		return err
	}
	return c.JSON(customer)
}

func (h *Handler) DeleteCustomer(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	customerID, err := uuid.Parse(c.Params("customerId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid customer_id"))
	}

	actorID, _ := c.Locals("user_id").(uuid.UUID)
	if err := h.service.DeleteCustomer(c.Context(), businessID, customerID, actorID); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// --- Customer Identity Endpoints ---

func (h *Handler) ListIdentities(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	customerID, err := uuid.Parse(c.Params("customerId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid customer_id"))
	}

	identities, err := h.service.ListIdentities(c.Context(), businessID, customerID)
	if err != nil {
		return err
	}
	return c.JSON(identities)
}

func (h *Handler) CreateIdentity(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	customerID, err := uuid.Parse(c.Params("customerId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid customer_id"))
	}

	var dto CreateIdentityDTO
	if err := c.Bind().JSON(&dto); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid request body: %w", err))
	}

	identity, err := h.service.CreateIdentity(c.Context(), businessID, customerID, dto)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(identity)
}

// --- Customer Address Endpoints ---

func (h *Handler) ListAddresses(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	customerID, err := uuid.Parse(c.Params("customerId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid customer_id"))
	}

	addresses, err := h.service.ListAddresses(c.Context(), businessID, customerID)
	if err != nil {
		return err
	}
	return c.JSON(addresses)
}

func (h *Handler) CreateAddress(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	customerID, err := uuid.Parse(c.Params("customerId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid customer_id"))
	}

	var dto CreateAddressDTO
	if err := c.Bind().JSON(&dto); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid request body: %w", err))
	}

	address, err := h.service.CreateAddress(c.Context(), businessID, customerID, dto)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(address)
}

func (h *Handler) UpdateAddress(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	customerID, err := uuid.Parse(c.Params("customerId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid customer_id"))
	}

	addressID, err := uuid.Parse(c.Params("addressId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid address_id"))
	}

	var dto UpdateAddressDTO
	if err := c.Bind().JSON(&dto); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid request body: %w", err))
	}

	address, err := h.service.UpdateAddress(c.Context(), businessID, customerID, addressID, dto)
	if err != nil {
		return err
	}
	return c.JSON(address)
}

func (h *Handler) DeleteAddress(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	customerID, err := uuid.Parse(c.Params("customerId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid customer_id"))
	}

	addressID, err := uuid.Parse(c.Params("addressId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid address_id"))
	}

	if err := h.service.DeleteAddress(c.Context(), businessID, customerID, addressID); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// --- Customer Import Endpoints ---

func (h *Handler) CreateImport(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	var fileData []byte
	var fileName string

	fileHeader, err := c.FormFile("file")
	if err == nil && fileHeader != nil {
		fileName = fileHeader.Filename
		file, err := fileHeader.Open()
		if err != nil {
			return apperrors.Invalid(fmt.Errorf("open uploaded file: %w", err))
		}
		defer file.Close()
		fileData, err = io.ReadAll(file)
		if err != nil {
			return apperrors.Invalid(fmt.Errorf("read uploaded file: %w", err))
		}
	} else {
		fileData = c.Body()
		fileName = "import.json"
	}

	if len(fileData) == 0 {
		return apperrors.Invalid(fmt.Errorf("file upload or body data is required"))
	}

	imp, err := h.service.CreateImport(c.Context(), businessID, fileName, fileData)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(imp)
}

func (h *Handler) GetImport(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	importID, err := uuid.Parse(c.Params("importId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid import_id"))
	}

	imp, err := h.service.GetImport(c.Context(), businessID, importID)
	if err != nil {
		return err
	}
	return c.JSON(imp)
}

func (h *Handler) PreviewImport(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	importID, err := uuid.Parse(c.Params("importId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid import_id"))
	}

	preview, err := h.service.PreviewImport(c.Context(), businessID, importID)
	if err != nil {
		return err
	}
	return c.JSON(preview)
}

func (h *Handler) CommitImport(c fiber.Ctx) error {
	businessID, err := parseBusinessID(c)
	if err != nil {
		return err
	}

	importID, err := uuid.Parse(c.Params("importId"))
	if err != nil {
		return apperrors.NotFound(fmt.Errorf("invalid import_id"))
	}

	imp, err := h.service.CommitImport(c.Context(), businessID, importID)
	if err != nil {
		return err
	}
	return c.JSON(imp)
}
