/** An error answer of the demo's API, like the server's {"error": ...} responses. */
export class HttpError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}
