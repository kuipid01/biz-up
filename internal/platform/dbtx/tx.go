package dbtx

import (
	"context"

	"gorm.io/gorm"
)

// transactionKey carries a transaction-scoped GORM handle across repository
// calls. It keeps transaction ownership explicit at the service/use-case layer.
type transactionKey struct{}

// Transaction starts an explicit database transaction and commits only when fn
// succeeds. Returning an error rolls back every participating repository write.
func Transaction(ctx context.Context, db *gorm.DB, fn func(context.Context) error) error {
	if db == nil {
		return fn(ctx)
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := context.WithValue(ctx, transactionKey{}, tx)
		return fn(txCtx)
	})
}

// DB selects the transaction-scoped GORM handle when one is active. Repositories
// outside a transaction continue to use their normal database handle.
func DB(ctx context.Context, fallback *gorm.DB) *gorm.DB {
	if tx, ok := ctx.Value(transactionKey{}).(*gorm.DB); ok && tx != nil {
		return tx.WithContext(ctx)
	}
	if fallback == nil {
		return nil
	}
	return fallback.WithContext(ctx)
}
