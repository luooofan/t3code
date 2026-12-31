import {
  closestCenter,
  DndContext,
  DragOverlay,
  KeyboardSensor,
  PointerSensor,
  pointerWithin,
  useDraggable,
  useDroppable,
  useSensor,
  useSensors,
} from "@dnd-kit/core";
import type { ScopedProjectRef } from "@t3tools/contracts/environment";
import type { ProjectScript } from "@t3tools/contracts/project";
import { T, useGT } from "gt-react";
import { CornerDownLeftIcon, GripVerticalIcon, PlusIcon, XIcon } from "lucide-react";
import { useId, useState } from "react";
import { createPortal } from "react-dom";

import { cn } from "~/lib/utils";
import { moveAction, resolveActionLayout, useProjectActionLayout } from "./projectActionLayout";
import { Button } from "./ui/button";
import {
  Dialog,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogPanel,
  DialogPopup,
  DialogTitle,
} from "./ui/dialog";
import { usePortalContainer } from "./ui/portal-container";
import { Switch } from "./ui/switch";

export function ProjectActionLayoutDialog({
  projectRef,
  scripts,
  onClose,
}: {
  projectRef: ScopedProjectRef;
  scripts: readonly ProjectScript[];
  onClose: () => void;
}) {
  const gt = useGT();
  const [saved, save] = useProjectActionLayout(projectRef);
  const [draft, setDraft] = useState(saved);
  const [dragged, setDragged] = useState<string | null>(null);
  const portal = usePortalContainer();
  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 4 } }),
    useSensor(KeyboardSensor),
  );
  const rows = resolveActionLayout(draft, scripts);
  const hiddenIds = new Set(draft.hidden);
  const isHidden = (script: ProjectScript) => hiddenIds.has(script.id);
  const hidden = rows.flat().filter(isHidden);
  const layout = {
    enabled: draft.enabled,
    rows: rows.map((row) => row.map((script) => script.id)),
    hidden: hidden.map((script) => script.id),
  };
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogPopup className="max-w-2xl" showCloseButton={false}>
        <DialogHeader>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <DialogTitle>{gt`Edit quick actions`}</DialogTitle>
            <label className="flex items-center gap-2 text-xs text-muted-foreground">
              <T>Show quick actions</T>
              <Switch
                checked={draft.enabled}
                onCheckedChange={(enabled) => setDraft({ ...draft, enabled })}
              />
            </label>
          </div>
          <DialogDescription className="sr-only">
            <T>
              Drag actions to arrange them above the composer. Hidden actions stay in the Actions
              menu.
            </T>
          </DialogDescription>
        </DialogHeader>
        <DialogPanel>
          {draft.enabled && hidden.length < scripts.length && (
            <DndContext
              sensors={sensors}
              collisionDetection={(args) =>
                args.pointerCoordinates ? pointerWithin(args) : closestCenter(args)
              }
              onDragStart={({ active }) => setDragged(String(active.id))}
              onDragCancel={() => setDragged(null)}
              onDragEnd={({ active, over }) => {
                setDragged(null);
                const target = over?.data.current;
                if (target && typeof target.row === "number" && typeof target.index === "number") {
                  setDraft(moveAction(layout, String(active.id), target.row, target.index));
                }
              }}
            >
              <div className="flex flex-col gap-3">
                {rows.map((row, r) =>
                  row.every(isHidden) ? null : (
                    <div
                      key={row[0]!.id}
                      className="flex flex-wrap items-stretch gap-x-2 gap-y-1.5"
                    >
                      {row.map((script, i) =>
                        isHidden(script) ? null : (
                          <LayoutAction
                            key={script.id}
                            script={script}
                            row={r}
                            index={i}
                            onHide={() =>
                              setDraft({ ...layout, hidden: [...layout.hidden, script.id] })
                            }
                          />
                        ),
                      )}
                      <DropTarget row={r} index={row.length} side="end" />
                    </div>
                  ),
                )}
                <DropTarget row={rows.length} index={0} side="new" />
              </div>
              {createPortal(
                <DragOverlay className="pointer-events-none" dropAnimation={null} zIndex={100}>
                  {dragged !== null && (
                    <div className="flex h-full items-center gap-1 rounded-lg border bg-popover px-2 text-xs shadow-md">
                      <GripVerticalIcon className="size-3.5 shrink-0" />
                      <span dir="auto" className="truncate">
                        {scripts.find((s) => s.id === dragged)?.name}
                      </span>
                    </div>
                  )}
                </DragOverlay>,
                portal ?? document.body,
              )}
            </DndContext>
          )}
          {draft.enabled && hidden.length > 0 && (
            <div className="space-y-1.5">
              <div className="text-xs text-muted-foreground">
                <T>Hidden actions</T>
              </div>
              <div className="flex flex-wrap gap-1.5">
                {hidden.map((script) => (
                  <Button
                    key={script.id}
                    size="xs"
                    variant="ghost-muted"
                    className="max-w-full"
                    aria-label={gt`Show ${{ name: script.name }}`}
                    onClick={() =>
                      setDraft({
                        ...layout,
                        hidden: layout.hidden.filter((id) => id !== script.id),
                      })
                    }
                  >
                    <PlusIcon />
                    <span className="truncate" dir="auto">
                      {script.name}
                    </span>
                  </Button>
                ))}
              </div>
            </div>
          )}
        </DialogPanel>
        <DialogFooter variant="bare">
          <Button variant="ghost" onClick={onClose}>
            <T>Cancel</T>
          </Button>
          <Button
            onClick={() => {
              save(layout);
              onClose();
            }}
          >
            <T>Save</T>
          </Button>
        </DialogFooter>
      </DialogPopup>
    </Dialog>
  );
}

function LayoutAction({
  script,
  row,
  index,
  onHide,
}: {
  script: ProjectScript;
  row: number;
  index: number;
  onHide: () => void;
}) {
  const gt = useGT();
  const { attributes, listeners, setNodeRef, isDragging } = useDraggable({ id: script.id });
  return (
    <div className="relative flex max-w-full items-center rounded-md border bg-popover">
      <button
        type="button"
        ref={setNodeRef}
        {...attributes}
        {...listeners}
        aria-label={gt`Move ${{ item: script.name }}`}
        className={cn(
          "flex min-w-0 cursor-grab touch-none items-center gap-1 rounded-md py-1.5 ps-1.5 pe-1 text-xs font-medium focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring",
          isDragging && "opacity-40",
        )}
      >
        <GripVerticalIcon className="size-3.5 shrink-0 text-muted-foreground" />
        <span dir="auto" className="truncate">
          {script.name}
        </span>
      </button>
      <Button
        type="button"
        size="icon-xs"
        variant="ghost-muted"
        aria-label={gt`Hide ${{ name: script.name }}`}
        onClick={onHide}
      >
        <XIcon />
      </Button>
      <DropTarget row={row} index={index} side="before" />
      <DropTarget row={row} index={index + 1} side="after" />
    </div>
  );
}

// The two halves of a chip are separate insertion points, including across wrapped lines.
function DropTarget({
  row,
  index,
  side,
}: {
  row: number;
  index: number;
  side: "before" | "after" | "end" | "new";
}) {
  const id = useId();
  const { isOver, setNodeRef } = useDroppable({ id, data: { row, index } });
  return (
    <div
      ref={setNodeRef}
      className={cn(
        side === "new"
          ? "flex items-center justify-center gap-1.5 rounded-md border border-dashed border-border/60 py-1.5 text-xs text-muted-foreground"
          : side === "end"
            ? "grow"
            : "pointer-events-none absolute -inset-y-1",
        side === "before" && "-start-1 end-1/2",
        side === "after" && "-end-1 start-1/2",
        isOver &&
          (side === "new"
            ? "border-primary bg-primary/10 text-foreground"
            : side === "after"
              ? "border-e-2 border-primary"
              : "border-s-2 border-primary"),
      )}
    >
      {side === "new" && (
        <>
          <CornerDownLeftIcon className="size-3.5" />
          <T>Drag here to start a new row</T>
        </>
      )}
    </div>
  );
}
