import type React from 'react';
import { isItemUpdatable, isSafeHttpUrl } from '../../lib/domain';
import type { ManagedItem } from '../../types';
import { Badge, Button, ExternalLinkIcon } from '../ui';

export interface ItemActionsCellProps {
  item: ManagedItem;
  nodeName: string;
  selectedVer: string;
  hideNotesLink?: boolean;
  onOpenUpdateModal: (item: ManagedItem, targetVersion: string) => void;
  onSkipItem: (item: ManagedItem, targetVersion: string) => void;
  onUnskipItem: (item: ManagedItem) => void;
  onRollbackService: (nodeName: string, serviceName: string) => void;
}

/**
 * Renders remediation controls (Update / Update & fix, Skip / Unskip, Roll back, Notes) for an item row.
 */
export const ItemActionsCell: React.FC<ItemActionsCellProps> = ({
  item,
  nodeName,
  selectedVer,
  hideNotesLink = false,
  onOpenUpdateModal,
  onSkipItem,
  onUnskipItem,
  onRollbackService,
}) => {
  const updatable = isItemUpdatable(item);

  return (
    <div className="flex gap-1.5 items-center flex-wrap">
      {updatable && (
        <>
          <Button
            variant={item.crit_count > 0 || item.broken_linkage ? 'danger' : 'primary'}
            onClick={() => onOpenUpdateModal(item, selectedVer)}
          >
            {item.broken_linkage ? 'Update & fix' : 'Update'}
          </Button>

          {item.skipped ? (
            <>
              <Badge tone="skip">Skipped {item.skipped_version}</Badge>
              <Button variant="ghost" onClick={() => onUnskipItem(item)}>
                Unskip
              </Button>
            </>
          ) : (
            item.outdated && (
              <Button
                variant="ghost"
                disabled={selectedVer === item.current_version}
                title={
                  selectedVer === item.current_version
                    ? 'Select a version other than current to skip'
                    : undefined
                }
                onClick={() => onSkipItem(item, selectedVer)}
              >
                Skip
              </Button>
            )
          )}

          {item.has_rollback && (
            <Button variant="ghost" onClick={() => onRollbackService(nodeName, item.name)}>
              {item.rollback_version ? `Roll back to ${item.rollback_version}` : 'Roll back'}
            </Button>
          )}
        </>
      )}

      {!hideNotesLink && item.release_notes_url && isSafeHttpUrl(item.release_notes_url) && (
        <a
          className="btn btn-ghost no-underline inline-flex items-center gap-1"
          href={item.release_notes_url}
          target="_blank"
          rel="noopener noreferrer"
        >
          <span>Notes</span>
          <ExternalLinkIcon size={13} />
        </a>
      )}
    </div>
  );
};
