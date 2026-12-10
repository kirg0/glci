class Glci < Formula
  desc "Validate and run GitLab CI/CD pipelines locally"
  homepage "https://github.com/kirg0/glci"
  version "1.1.0"
  license "Apache-2.0"

  on_macos do
    on_intel do
      url "https://github.com/kirg0/glci/releases/download/v1.1.0/glci_1.1.0_darwin_amd64.tar.gz"
      sha256 "8d2b9f184106bd94b22ff8ea00348770015fd481c95773822283b694cd1f18fa"
    end
    on_arm do
      url "https://github.com/kirg0/glci/releases/download/v1.1.0/glci_1.1.0_darwin_arm64.tar.gz"
      sha256 "3d1f66aaacda8870321f81c3141a4aa45c376f4974372f27a6e06b5193de1413"
    end
  end

  on_linux do
    on_intel do
      url "https://github.com/kirg0/glci/releases/download/v1.1.0/glci_1.1.0_linux_amd64.tar.gz"
      sha256 "1ecf9635ad1161073cdf3337a8cae7dc54029656102f3ae358b3ca770f39cb70"
    end
    on_arm do
      url "https://github.com/kirg0/glci/releases/download/v1.1.0/glci_1.1.0_linux_arm64.tar.gz"
      sha256 "9472c09e32cec81f21c3f457c5e5d4a974a750714952b9f9022b269bd66942b7"
    end
  end

  def install
    bin.install "glci"
  end

  test do
    (testpath/".gitlab-ci.yml").write "job: {script: [\"true\"]}\n"
    assert_match "\"version\":\"#{version}\"", shell_output("#{bin}/glci lint --output json")
  end
end
