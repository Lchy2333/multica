import { providerDisplayName } from "@multica/core/runtimes";
import { RUNTIME_PROFILE_RUNTIME_TYPES } from "@multica/core/types";

// Muse app is also a daemon provider, but cannot be used as a profile type.
export const callerProviderOptions = [...RUNTIME_PROFILE_RUNTIME_TYPES, "museapp"]
  .map((value) => ({ value, label: providerDisplayName(value) }))
  .sort((a, b) => a.label.localeCompare(b.label, "en"));

export function callerProviderParam(value: string | null): string | null {
  return callerProviderOptions.some((option) => option.value === value) ? value : null;
}
