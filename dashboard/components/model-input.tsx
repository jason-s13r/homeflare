import { Autocomplete } from "@cloudflare/kumo";

/**
 * A text field with a list of suggestions that opens when tapped (unlike a
 * datalist, which phones barely show). Any text is still accepted.
 */
export function ModelInput(props: {
  value: string;
  onChange: (v: string) => void;
  items: string[];
  label?: string;
  ariaLabel?: string;
  placeholder?: string;
  hint?: (item: string) => string | undefined;
  className?: string;
}) {
  return (
    <div className={props.className}>
      <Autocomplete
        items={props.items}
        value={props.value}
        onValueChange={(v) => props.onChange(String(v ?? ""))}
        openOnInputClick
        label={props.label}
      >
        <Autocomplete.InputGroup
          className="w-full font-mono"
          placeholder={props.placeholder}
        />
        <Autocomplete.Content>
          <Autocomplete.Empty className="px-3 py-2 text-sm text-kumo-subtle">
            No suggestions: any name works.
          </Autocomplete.Empty>
          <Autocomplete.List>
            {(item: string) => (
              <Autocomplete.Item key={item} value={item}>
                <span className="flex w-full items-baseline justify-between gap-3">
                  <span className="font-mono">{item}</span>
                  {props.hint?.(item) && (
                    <span className="shrink-0 text-xs text-kumo-subtle">
                      {props.hint(item)}
                    </span>
                  )}
                </span>
              </Autocomplete.Item>
            )}
          </Autocomplete.List>
        </Autocomplete.Content>
      </Autocomplete>
    </div>
  );
}
