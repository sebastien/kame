class Kame < Formula
  desc "Build tool for projects described with Kame"
  homepage "https://github.com/sebastien/kame"
  version "0.8.0"

  on_macos do
    depends_on arch: :arm64
    depends_on macos: :sequoia
    url "https://github.com/sebastien/kame/releases/download/v0.8.0/kame-darwin-arm64"
    sha256 "bd682ca8efae05dbf32cd7853e5ac81c99259f8b8726f4ebbe8d6b9ac639ddb2"
  end

  on_linux do
    on_arm do
      url "https://github.com/sebastien/kame/releases/download/v0.8.0/kame-linux-arm64"
      sha256 "f6a5e819fb77cabb8d79e4afbfaf028cb19eab1750bff79ad860536f101781e8"
    end
    on_intel do
      url "https://github.com/sebastien/kame/releases/download/v0.8.0/kame-linux-x86_64"
      sha256 "d9b5b51e13256710b245179f8835bb838f6f67256121d08e836f4503e74c9d8a"
    end
  end

  def install
    bin.install Dir["kame-*"].first => "kame"
    # The same binary as `kash` runs Kash scripts and, on a terminal, the REPL.
    bin.install_symlink "kame" => "kash"
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/kame --version")
    assert_equal "kash\n", pipe_output("#{bin}/kash", "$ echo kash\n")
  end
end
