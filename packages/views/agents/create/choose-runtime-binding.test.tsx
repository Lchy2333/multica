// @vitest-environment jsdom

import { cleanup, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { configStore } from "@multica/core/config";
import { CALLER_RUNTIME_BINDING_FLAG } from "@multica/core/feature-flags";
import { renderWithI18n } from "../../test/i18n";
import { ChooseRuntimePage } from "./choose-runtime-page";

const push = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/auth", () => ({ useAuthStore: () => null }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    agents: () => "/acme/agents",
    newAgentManual: () => "/acme/agents/new/manual",
  }),
}));
vi.mock("@multica/core/runtimes/queries", () => ({
  runtimeListOptions: () => ({ queryKey: ["runtimes"], queryFn: () => [] }),
}));
vi.mock("@multica/core/runtimes/qoder", () => ({
  qoderOptions: () => ({ queryKey: ["qoder"], queryFn: () => null }),
}));
vi.mock("@multica/core/workspace/queries", () => ({
  memberListOptions: () => ({ queryKey: ["members"], queryFn: () => [] }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ searchParams: new URLSearchParams("squad=squad-1"), push }),
  useBackOrReplace: () => vi.fn(),
}));
vi.mock("./runtime-choice-list", () => ({
  RuntimeChoiceList: () => <div>Fixed runtime list</div>,
  qoderChoiceState: () => null,
}));

function mount() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  renderWithI18n(
    <QueryClientProvider client={queryClient}>
      <ChooseRuntimePage />
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  configStore.getState().setFeatureFlags();
  push.mockClear();
});

describe("agent runtime binding chooser", () => {
  it("preserves the fixed runtime flow when the server omits the flag", () => {
    mount();
    expect(screen.getByText("Fixed runtime list")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Bind to caller" })).not.toBeInTheDocument();
  });

  it("lets the caller choose a provider without any registered runtimes", async () => {
    const user = userEvent.setup();
    configStore.getState().setFeatureFlags({ [CALLER_RUNTIME_BINDING_FLAG]: true });
    mount();
    await user.click(screen.getByRole("button", { name: "Bind to caller" }));
    expect(screen.queryByText("Fixed runtime list")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next" })).toBeDisabled();
    await user.click(screen.getByRole("combobox", { name: "Provider" }));
    await user.click(await screen.findByRole("option", { name: "Codex" }));
    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(push).toHaveBeenCalledWith("/acme/agents/new/manual?squad=squad-1&provider=codex");
  });
});
