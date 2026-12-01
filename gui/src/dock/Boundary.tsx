import { Component, type ReactNode } from "react";
import { bridge } from "../api/client";
import { Button, Empty } from "../ui/basic";

interface Props {
  children: ReactNode;
  /** What shows instead. */
  broken?: (error: Error, retry: () => void) => ReactNode;
  onError?: (error: Error) => void;
}

/** Keeps what breaks from taking the window with it. */
export class Boundary extends Component<Props, { error?: Error }> {
  state: { error?: Error } = {};
  static getDerivedStateFromError(error: Error) {
    return { error };
  }
  componentDidCatch(error: Error): void {
    this.props.onError?.(error);
    void bridge().call("app.log", { message: `${error.message}\n${error.stack ?? ""}` }).catch(() => undefined);
  }
  render() {
    const { error } = this.state;
    if (!error) return this.props.children;
    const retry = () => this.setState({ error: undefined });
    if (this.props.broken) return this.props.broken(error, retry);
    return (
      <Empty title="This panel broke" actions={<Button onClick={retry}>Try again</Button>}>
        {error.message}
      </Empty>
    );
  }
}
