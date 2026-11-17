package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/kuipid01/bizup/internal/config"
	"github.com/kuipid01/bizup/internal/database"
)

// purge-stubs removes abandoned invitation placeholders: accounts with no
// password, no Google link and no verified email that never became active
// members. Accounts with any active/suspended membership are always retained.
func main() {
	days := flag.Int("days", 30, "delete stubs older than this many days")
	dryRun := flag.Bool("dry-run", false, "report how many stubs would be deleted without deleting")
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	db, err := database.Connect(cfg.DatabaseConfig.URL())
	if err != nil {
		log.Fatalf("connect database: %v", err)
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -*days)
	query := `
		DELETE FROM users u
		WHERE u.password_hash IS NULL
		  AND u.google_subject IS NULL
		  AND u.email_verified_at IS NULL
		  AND u.deleted_at IS NULL
		  AND u.created_at < ?
		  AND NOT EXISTS (
		      SELECT 1 FROM business_members bm
		      WHERE bm.user_id = u.id AND bm.status IN ('active', 'suspended')
		  )
		  AND NOT EXISTS (
		      SELECT 1 FROM business_invitations bi
		      WHERE bi.user_id = u.id AND bi.status = 'pending' AND bi.expires_at > NOW()
		  )`
	if *dryRun {
		var count int64
		if err := db.Raw(`SELECT COUNT(*) FROM users u
			WHERE u.password_hash IS NULL AND u.google_subject IS NULL
			  AND u.email_verified_at IS NULL AND u.deleted_at IS NULL
			  AND u.created_at < ?
			  AND NOT EXISTS (SELECT 1 FROM business_members bm WHERE bm.user_id = u.id AND bm.status IN ('active','suspended'))
			  AND NOT EXISTS (SELECT 1 FROM business_invitations bi WHERE bi.user_id = u.id AND bi.status = 'pending' AND bi.expires_at > NOW())`,
			cutoff).Scan(&count).Error; err != nil {
			log.Fatalf("count stubs: %v", err)
		}
		fmt.Printf("dry run: %d abandoned invitation stub(s) older than %d days\n", count, *days)
		return
	}
	result := db.WithContext(context.Background()).Exec(query, cutoff)
	if result.Error != nil {
		log.Fatalf("purge stubs: %v", result.Error)
	}
	fmt.Printf("purged %d abandoned invitation stub(s) older than %d days\n", result.RowsAffected, *days)
	os.Exit(0)
}
