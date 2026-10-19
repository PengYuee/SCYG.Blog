package article

import "context"

// GetIndexSource returns the trusted current snapshot, including explicit deletion.
// It is not an end-user content read and deliberately does not install a principal.
func (service *Service) GetIndexSource(ctx context.Context, id int64) (IndexSource, error) {
	return service.repo.getIndexSource(ctx, id)
}

// ConfirmIndexed advances only indexing progress without editing or notifying content.
func (service *Service) ConfirmIndexed(ctx context.Context, id int64, version uint64) (IndexSource, error) {
	return service.repo.confirmIndexed(ctx, id, version)
}

// IndexUpperID fixes a finite replay boundary before pagination starts.
func (service *Service) IndexUpperID(ctx context.Context) (int64, error) {
	return service.repo.indexUpperID(ctx)
}

// IndexPendingPage keyset-pages mismatches, including soft-deleted articles.
func (service *Service) IndexPendingPage(ctx context.Context, after, upper int64, limit int) ([]IndexNotification, error) {
	return service.repo.indexPendingPage(ctx, after, upper, limit)
}

// IndexNotifier owns best-effort notification after a successful outer commit.
// Implementations must log publication failures without failing the saved write.
type IndexNotifier interface {
	ArticleCommitted(context.Context, int64, uint64)
}

// WithIndexNotifier returns a service copy wired before application construction.
// The original service and caller-owned transaction methods remain unchanged.
func (service *Service) WithIndexNotifier(notifier IndexNotifier) *Service {
	copy := *service
	copy.indexNotifier = notifier
	return &copy
}

// NotifyCommitted is called only by the successful outer transaction owner.
// InTx methods deliberately never notify; this avoids premature or duplicate events.
func (service *Service) NotifyCommitted(ctx context.Context, result Result) {
	if service.indexNotifier != nil {
		service.indexNotifier.ArticleCommitted(ctx, result.ID, result.Version)
	}
}
