import type { ProjectScript } from "@t3tools/contracts/project";
import { useGT } from "gt-react";
import { EllipsisIcon } from "lucide-react";
import { useLayoutEffect, useRef, useState } from "react";

import { useMediaQuery } from "../hooks/useMediaQuery";
import { observeResize } from "../lib/observeResize";

import { ScriptIcon } from "./projectScriptEditor";
import { Button } from "./ui/button";
import { Menu, MenuItem, MenuItemLabel, MenuPopup, MenuTrigger } from "./ui/menu";

export function ProjectActionBar({
  scripts,
  onRunScript,
}: {
  scripts: readonly ProjectScript[];
  onRunScript: (script: ProjectScript) => void;
}) {
  const gt = useGT();
  const maxRows = useMediaQuery("(max-height: 40rem)") ? 2 : 3;
  const bar = useRef<HTMLDivElement>(null);
  const [visibleCount, setVisibleCount] = useState(scripts.length);

  // Keep overflowed buttons measurable so changing fonts or the panel width can bring them back.
  // oxlint-disable-next-line t3code/no-unreasoned-state-sync -- fit the action buttons to the measured composer width before paint
  useLayoutEffect(() => {
    const row = bar.current;
    if (!row) return;
    const buttons = Array.from(row.querySelectorAll<HTMLElement>("[data-action-button]"));
    const more = row.querySelector<HTMLElement>("[data-action-more]");
    if (!more) return;
    const measure = () => {
      const gap = parseFloat(getComputedStyle(row).columnGap);
      const width = row.getBoundingClientRect().width;
      const moreWidth = more.getBoundingClientRect().width;
      let line = 1;
      let used = 0;
      let countWithMenu = 0;
      for (const [index, button] of buttons.entries()) {
        const buttonWidth = button.getBoundingClientRect().width;
        if (used && used + gap + buttonWidth > width) {
          line++;
          used = 0;
        }
        if (line > maxRows) {
          setVisibleCount(countWithMenu);
          return;
        }
        used += (used ? gap : 0) + buttonWidth;
        // Reserve room for the menu only if another row would exceed the height budget.
        if (line < maxRows || used + gap + moreWidth <= width) countWithMenu = index + 1;
      }
      setVisibleCount(scripts.length);
    };
    measure();
    return observeResize([row, more, ...buttons], measure);
  }, [scripts, maxRows]);

  return (
    <div
      ref={bar}
      data-project-action-bar
      role="group"
      aria-label={gt`Project actions`}
      className="relative mb-2 flex min-w-0 flex-wrap items-center gap-1.5 rounded-lg surface-glass"
    >
      {scripts.map((script, index) => (
        <Button
          key={script.id}
          type="button"
          size="xs"
          variant="outline"
          data-action-button
          aria-label={gt`Run ${{ name: script.name }}`}
          title={script.name}
          className="max-w-[min(100%,14rem)] shrink-0 aria-hidden:invisible aria-hidden:absolute aria-hidden:start-0"
          aria-hidden={index >= visibleCount}
          onClick={() => onRunScript(script)}
        >
          <ScriptIcon icon={script.icon} className="size-3.5" />
          <span className="truncate">{script.name}</span>
        </Button>
      ))}
      <Menu>
        <MenuTrigger
          render={<Button type="button" size="icon-xs" variant="outline" />}
          data-action-more
          aria-label={gt`Script actions`}
          aria-hidden={visibleCount >= scripts.length}
          className="shrink-0 aria-hidden:invisible aria-hidden:absolute aria-hidden:start-0"
        >
          <EllipsisIcon className="size-4" />
        </MenuTrigger>
        <MenuPopup align="end" side="top">
          {scripts.slice(visibleCount).map((script) => (
            <MenuItem key={script.id} onClick={() => onRunScript(script)}>
              <ScriptIcon icon={script.icon} className="size-4" />
              <MenuItemLabel>{script.name}</MenuItemLabel>
            </MenuItem>
          ))}
        </MenuPopup>
      </Menu>
    </div>
  );
}
