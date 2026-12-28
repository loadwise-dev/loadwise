export function Signup({ value }: { value: string }) {
  return (
    <form>
      <input type="email" name="email" aria-label="Email" defaultValue={value} />
    </form>
  );
}
