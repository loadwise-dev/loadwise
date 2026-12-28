export function Signup() {
  return (
    <form>
      <input type="email" name="email" id="email" className="field" aria-label="Your email" required />
      <button type="submit">Save</button>
    </form>
  );
}
