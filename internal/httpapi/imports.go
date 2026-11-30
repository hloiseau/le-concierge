package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/hloiseau/le-concierge/internal/store"
	"github.com/hloiseau/le-concierge/internal/upstream"
)

const importInterval = 5 * time.Minute

func (s *Server) RunImports(ctx context.Context) {
	sources := s.diagnosticSources()
	if !s.Config.ErisAutoImports || len(s.Config.AdminIDs) == 0 || sources.SeerrURL == "" || len(sources.ImportServices()) == 0 {
		return
	}
	ticker := time.NewTicker(importInterval)
	defer ticker.Stop()
	for {
		for _, service := range sources.ImportServices() {
			cycle, cancel := context.WithTimeout(ctx, 90*time.Second)
			err := s.checkImports(cycle, sources, service)
			cancel()
			if err != nil && ctx.Err() == nil {
				slog.Warn("Eris import check incomplete", "service", service.Name)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) checkImports(ctx context.Context, sources upstream.DiagnosticSources, service upstream.ImportService) error {
	queue, err := s.Upstream.ImportQueue(ctx, service)
	if err != nil {
		return err
	}
	blocked := upstream.BlockedTransfers(queue)
	active := map[string]bool{}
	for _, job := range blocked {
		active[job.TransferKey()] = true
	}
	scope := service.Scope(sources.SeerrURL)
	cases, err := s.Store.ActiveImportCases(ctx, scope)
	if err != nil {
		return err
	}
	var problems error
	for _, row := range cases {
		if err := s.reconcileImport(ctx, sources, service, row, active[row.Transfer]); err != nil {
			problems = errors.Join(problems, err)
		}
	}
	var requests []upstream.SeerrRequestedMedia
	for _, job := range blocked {
		seen, err := s.Store.ImportKnown(ctx, scope, job.TransferKey())
		if err != nil {
			return err
		}
		if seen {
			continue
		}
		if requests == nil {
			requests, err = s.Upstream.SeerrRequestedMedia(ctx, sources.SeerrURL, sources.SeerrKey)
			if err != nil {
				return err
			}
		}
		if err := s.handleBlockedImport(ctx, sources, service, job, requests); err != nil {
			problems = errors.Join(problems, err)
		}
	}
	return problems
}

func (s *Server) handleBlockedImport(ctx context.Context, sources upstream.DiagnosticSources, service upstream.ImportService, job upstream.BlockedImport, requests []upstream.SeerrRequestedMedia) error {
	d, err := s.Upstream.InspectImport(ctx, sources, service, job, requests)
	if err != nil {
		// An unavailable source cannot authorize an import. A member of the
		// admin team can inspect this item even if Seerr reporting is offline.
		d.Reason = "source_unverified"
	}
	if d.Certain() {
		// The operator may have intervened during the reads. Repeat the queue,
		// request, preview and filename checks immediately before reserving.
		queue, err := s.Upstream.ImportQueue(ctx, service)
		if err != nil {
			return err
		}
		found := false
		for _, fresh := range upstream.BlockedTransfers(queue) {
			if fresh.ID != job.ID || fresh.TransferKey() != job.TransferKey() {
				continue
			}
			found = true
			verified, err := s.Upstream.InspectImport(ctx, sources, service, fresh, requests)
			if err != nil || verified != d || fresh.MovieID != job.MovieID || fresh.SeriesID != job.SeriesID || fresh.EpisodeID != job.EpisodeID {
				d = upstream.ImportDecision{Reason: "changed"}
			}
			break
		}
		if !found {
			return nil
		}
	}
	row := store.ImportCase{Scope: service.Scope(sources.SeerrURL), Transfer: job.TransferKey(), Service: service.Name, QueueID: job.ID,
		RequestID: d.RequestID, MediaID: d.ReviewMediaID, State: "review", Reason: d.Reason, ItemID: job.MovieID, ExternalID: job.Movie.TMDBID}
	if service.Name == "sonarr" {
		row.ItemID, row.ExternalID, row.EpisodeID = job.SeriesID, job.Series.TVDBID, job.EpisodeID
	}
	if d.Certain() {
		row.State = "sending"
	}
	added, err := s.Store.NewImportCase(ctx, row)
	if err != nil || !added {
		return err
	}
	if row.State == "review" {
		return s.reportImport(ctx, sources, row)
	}
	id, err := s.Upstream.SubmitImport(ctx, service, d)
	// Preserve an ambiguous outcome even if the original cycle timed out.
	done, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
	defer cancel()
	if err != nil {
		return s.reviewImport(done, sources, row, "receipt_unverified")
	}
	_, err = s.Store.SetImportState(done, row, "queued", "", id)
	return err
}

func importReviewReason(code string) string {
	switch code {
	case "request_unverified":
		return "La demande approuvée ou sa destination reste à identifier."
	case "file_unverified":
		return "Vérifier le fichier et son association au film ou à l’épisode."
	case "changed":
		return "Les éléments ont changé pendant la vérification."
	case "receipt_unverified":
		return "Le résultat de l’envoi est incertain. Vérifier la file avant toute nouvelle action."
	case "file_unconfirmed":
		return "Le traitement n’a pas produit de fichier vérifiable pour cette demande."
	default:
		return "Une source nécessaire à la vérification est indisponible."
	}
}

func (s *Server) reportImport(ctx context.Context, sources upstream.DiagnosticSources, row store.ImportCase) error {
	// The private /diagnostic inbox already contains the case, independently
	// of delivery to Seerr. Never repost an issue after an uncertain receipt.
	if row.MediaID <= 0 || row.RequestID <= 0 {
		return nil
	}
	id, err := s.Upstream.ReportImport(ctx, sources, row.MediaID, row.RequestID, importReviewReason(row.Reason))
	if err != nil {
		return err
	}
	return s.Store.ImportIssueReceipt(ctx, row, id)
}

func (s *Server) reviewImport(ctx context.Context, sources upstream.DiagnosticSources, row store.ImportCase, reason string) error {
	changed, err := s.Store.SetImportState(ctx, row, "review", reason, row.CommandID)
	if err != nil || !changed {
		return err
	}
	row.Reason = reason
	return s.reportImport(ctx, sources, row)
}

func (s *Server) reconcileImport(ctx context.Context, sources upstream.DiagnosticSources, service upstream.ImportService, row store.ImportCase, blocked bool) error {
	if row.State == "review" {
		if row.Reason == "receipt_unverified" || row.Reason == "file_unconfirmed" {
			present, err := s.Upstream.ImportFilePresent(ctx, service, row.ItemID, row.ExternalID, row.EpisodeID)
			if err != nil || !present {
				return err
			}
			_, err = s.Store.SetImportState(ctx, row, "present", "", row.CommandID)
			return err
		}
		if blocked {
			return nil
		}
		// Removed from the complete blocked queue; this is not proof of import.
		_, err := s.Store.SetImportState(ctx, row, "withdrawn", "", row.CommandID)
		return err
	}
	age := time.Since(time.Unix(row.Updated, 0))
	if age < time.Minute {
		return nil
	}
	present, err := s.Upstream.ImportFilePresent(ctx, service, row.ItemID, row.ExternalID, row.EpisodeID)
	if err == nil && present {
		_, err = s.Store.SetImportState(ctx, row, "present", "", row.CommandID)
		return err
	}
	if row.State == "sending" {
		return s.reviewImport(ctx, sources, row, "receipt_unverified")
	}
	running, err := s.Upstream.ImportStillRunning(ctx, service, row.CommandID)
	if err == nil && running && age < 30*time.Minute {
		return nil
	}
	return s.reviewImport(ctx, sources, row, "file_unconfirmed")
}

func (s *Server) importInbox(ctx context.Context, user store.User, page int) string {
	const denied = "Cette file est réservée aux administrateurs."
	if !s.Config.Admin(user.DiscordID) {
		return denied
	}
	sources := s.diagnosticSources()
	var lines []string
	total := 0
	for _, service := range sources.ImportServices() {
		cases, err := s.Store.ActiveImportCases(ctx, service.Scope(sources.SeerrURL))
		if err != nil {
			return "La file privée des imports est indisponible."
		}
		for _, item := range cases {
			if item.State != "review" {
				continue
			}
			total++
			if total <= (page-1)*8 || len(lines) >= 8 {
				continue
			}
			line := fmt.Sprintf("• %s · file #%d", service.Name, item.QueueID)
			if item.RequestID > 0 {
				line += fmt.Sprintf(" · demande #%d", item.RequestID)
			}
			if item.IssueID > 0 {
				line += fmt.Sprintf(" · signalement Seerr #%d", item.IssueID)
			}
			lines = append(lines, line+" — "+importReviewReason(item.Reason))
		}
	}
	current, err := s.Store.User(ctx, user.ID)
	if err != nil || current.DiscordID != user.DiscordID || !s.Config.Admin(current.DiscordID) {
		return denied
	}
	if total == 0 {
		return "Aucun import soumis à vérification dans la file d’Eris."
	}
	if len(lines) == 0 {
		return "Cette page de la file des imports est vide."
	}
	return fmt.Sprintf("**Imports à vérifier · page %d/%d**\n", page, (total+7)/8) + strings.Join(lines, "\n")
}
