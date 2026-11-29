import { act, renderHook } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { useApprovalEdit } from "./use-approval-edit";

describe("useApprovalEdit", () => {
  it("keeps its own delta when uncontrolled and reports an emptied one as undefined", () => {
    const onChange = vi.fn();
    const { result } = renderHook(() => useApprovalEdit({ controlled: false, value: undefined, onChange }));
    act(() => result.current.emit(["movie:tmdb:90000001"], [], ""));
    expect(result.current.dropped).toEqual(["movie:tmdb:90000001"]);
    expect(onChange).toHaveBeenLastCalledWith({ drop: ["movie:tmdb:90000001"] });
    act(() => result.current.emit([], [], ""));
    expect(result.current.dropped).toEqual([]);
    expect(onChange).toHaveBeenLastCalledWith(undefined);
  });

  it("reads the caller's value when controlled", () => {
    const { result } = renderHook(() =>
      useApprovalEdit({ controlled: true, value: { note: "hello" }, onChange: vi.fn() }),
    );
    act(() => result.current.emit([], [], "changed"));
    expect(result.current.note).toBe("hello");
  });
});
