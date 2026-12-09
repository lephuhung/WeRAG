/**
 * Public legal and support pages (privacy, terms, support), in the two UI
 * locales. These are documents, not UI strings, so they live here rather
 * than in the i18n dictionaries; they are also the URLs a Microsoft
 * Marketplace listing points to.
 *
 * Operator details are in LEGAL_OPERATOR — fill them in before the pages
 * go public.
 */
import type { Locale } from "./i18n";

export const LEGAL_OPERATOR = {
  // TODO(legal): the registered company name, address and contact email.
  name: "[Tên đơn vị vận hành weRAG]",
  address: "[Địa chỉ trụ sở]",
  email: "[email hỗ trợ]",
  updated: "29/11/2026",
};

export type LegalBlock = { heading: string; paragraphs?: string[]; bullets?: string[] };
export type LegalDocument = { title: string; intro: string; sections: LegalBlock[] };
export type LegalPageKey = "privacy" | "terms" | "support";

const op = LEGAL_OPERATOR;

const vi: Record<LegalPageKey, LegalDocument> = {
  privacy: {
    title: "Chính sách quyền riêng tư",
    intro: `Chính sách này giải thích weRAG (gồm trang web, ứng dụng và add-in cho Microsoft Word) thu thập, sử dụng và bảo vệ dữ liệu của bạn như thế nào. weRAG do ${op.name} vận hành.`,
    sections: [
      {
        heading: "1. Dữ liệu chúng tôi thu thập",
        bullets: [
          "Thông tin tài khoản: tên đăng nhập, email, tổ chức bạn thuộc về và vai trò trong tổ chức.",
          "Nội dung bạn cung cấp: câu hỏi, tin nhắn, tệp tải lên kho tri thức hoặc vào cuộc trò chuyện.",
          "Nội dung văn bản Word: khi bạn dùng add-in, nội dung văn bản đang mở (hoặc đoạn bạn chọn) được gửi tới máy chủ weRAG để trả lời, kiểm tra chính tả, thể thức hoặc đề xuất viết lại.",
          "Dữ liệu sử dụng: số câu hỏi, số token, số trang đã xử lý, thời điểm sử dụng — để tính hạn mức gói cước.",
          "Dữ liệu kỹ thuật: địa chỉ IP, loại trình duyệt và thiết bị của từng phiên đăng nhập, nhật ký đăng nhập và lỗi — để vận hành và bảo mật dịch vụ (bạn xem và đăng xuất các phiên trong mục Bảo mật).",
          "Thông tin thanh toán: mã đơn và nội dung chuyển khoản. Chúng tôi không nhận và không lưu số thẻ.",
        ],
      },
      {
        heading: "2. Chúng tôi dùng dữ liệu để làm gì",
        bullets: [
          "Cung cấp dịch vụ: tìm kiếm, trả lời câu hỏi kèm trích dẫn, kiểm tra và soạn thảo văn bản.",
          "Tính hạn mức, gói cước và xác nhận thanh toán.",
          "Bảo mật, phát hiện lạm dụng và khắc phục lỗi.",
          "Cải thiện và huấn luyện mô hình: nội dung trò chuyện (câu hỏi, câu trả lời và các đoạn tài liệu được dùng để trả lời) cùng phản hồi bạn chủ động gửi (ví dụ bấm \"Không phải lỗi\" hoặc đánh giá câu trả lời) được dùng để cải thiện và huấn luyện các mô hình của chính weRAG.",
        ],
      },
      {
        heading: "3. Xử lý bằng trí tuệ nhân tạo",
        paragraphs: [
          "Trên dịch vụ weRAG do chúng tôi cung cấp, nhận dạng chữ (OCR), kiểm tra chính tả và một số trợ lý chạy trên máy chủ do chúng tôi vận hành. Các trợ lý cơ bản (Suy luận, Suy luận nâng cao, Soạn thảo văn bản, Trả lời nhanh, Tư vấn doanh nghiệp nhỏ – thuế) dùng mô hình ngôn ngữ của DeepSeek qua API: câu hỏi, lịch sử trò chuyện gần đây, ghi nhớ liên quan, nội dung văn bản bạn đang soạn hoặc tệp đính kèm, và các đoạn tài liệu liên quan được gửi tới máy chủ của DeepSeek ở nước ngoài để tạo câu trả lời. DeepSeek xử lý phần nội dung này theo điều khoản API của họ. Nội dung trò chuyện dùng để huấn luyện (mục 2) chỉ phục vụ mô hình của chính weRAG; chúng tôi không bán hay cung cấp nội dung tài liệu của bạn để bên khác huấn luyện mô hình (việc DeepSeek xử lý phần nội dung được gửi tới họ theo điều khoản API của DeepSeek, như nêu ở trên). Tổ chức tự triển khai weRAG trên máy chủ riêng có thể cấu hình mô hình khác; khi đó chính sách của tổ chức đó được áp dụng.",
          "Khi tính năng tìm kiếm web được bật, một câu truy vấn ngắn được tạo từ yêu cầu của bạn (không phải toàn bộ tài liệu) được gửi tới dịch vụ tìm kiếm đã cấu hình.",
        ],
      },
      {
        heading: "4. Chia sẻ dữ liệu",
        bullets: [
          "Trong tổ chức của bạn: theo quyền mà quản trị viên tổ chức thiết lập (ví dụ kho tri thức được chia sẻ).",
          "Nhà cung cấp hạ tầng phục vụ việc vận hành (máy chủ, lưu trữ), theo cam kết bảo mật.",
          "Nhà cung cấp mô hình AI DeepSeek, chỉ phần nội dung cần để trả lời khi bạn dùng các trợ lý cơ bản (xem mục 3).",
          "Khi pháp luật yêu cầu hoặc theo yêu cầu hợp pháp của cơ quan có thẩm quyền.",
          "Chúng tôi không bán dữ liệu cá nhân.",
        ],
      },
      {
        heading: "5. Lưu trữ và bảo mật",
        paragraphs: [
          "Dữ liệu được lưu trên máy chủ đặt tại Việt Nam (riêng nội dung gửi tới DeepSeek để tạo câu trả lời được xử lý ở nước ngoài, xem mục 3), truyền qua kết nối mã hóa HTTPS, phân quyền truy cập theo tổ chức và vai trò, và được sao lưu định kỳ.",
        ],
      },
      {
        heading: "6. Thời gian lưu giữ",
        paragraphs: [
          `Dữ liệu được giữ trong thời gian tài khoản còn hoạt động. Khi bạn xóa cuộc trò chuyện hoặc tài liệu, dữ liệu đó không còn truy cập được qua dịch vụ.`,
          "Bạn tự xóa tài khoản trong mục Tài khoản. Khi đó các cuộc trò chuyện, tệp đính kèm, ghi nhớ, thông báo và phiên đăng nhập của bạn bị xóa hẳn, kể cả tệp gốc trong kho lưu trữ; kho tri thức của tổ chức chỉ có mình bạn cũng bị xóa (trừ kho đang chia sẻ cho tổ chức khác hoặc công khai — trang xóa tài khoản cho biết trước). Tài khoản được ẩn danh nên email có thể đăng ký lại.",
          "Nội dung trò chuyện của bạn cũng được gỡ khỏi kho dữ liệu huấn luyện trong vòng vài ngày sau khi tài khoản bị xóa; các bộ dữ liệu đã trích ra để huấn luyện trước thời điểm đó và các bản sao lưu cũ không được sửa lại mà hết hạn theo chu kỳ của chúng. Nhật ký kỹ thuật thô của hệ thống tự hết hạn sau 30 ngày.",
          "Sau khi xóa tài khoản, chúng tôi vẫn giữ đơn hàng, hóa đơn và nhật ký kiểm toán (có thể chứa email của bạn) theo nghĩa vụ kế toán và an ninh; tài liệu bạn đã đưa vào kho tri thức của một tổ chức thuộc về tổ chức đó. Các bản sao lưu cũ tự hết hạn theo chu kỳ sao lưu.",
        ],
      },
      {
        heading: "7. Quyền của bạn",
        paragraphs: [
          `Theo pháp luật Việt Nam về bảo vệ dữ liệu cá nhân, bạn có quyền xem, sửa, xóa dữ liệu của mình, rút lại sự đồng ý và khiếu nại.`,
          "Bạn tự thực hiện trong mục Tài khoản: tải dữ liệu của tôi (tệp .zip gồm hồ sơ, tổ chức, cuộc trò chuyện, ghi nhớ, thông báo và đơn hàng), sửa hồ sơ, đổi email (có xác nhận qua email mới và liên kết hoàn tác gửi về email cũ) và xóa tài khoản. Rút lại sự đồng ý được thực hiện bằng cách xóa tài khoản.",
          `Yêu cầu khác hoặc khiếu nại: gửi tới ${op.email}.`,
        ],
      },
      {
        heading: "8. Add-in cho Microsoft Word",
        bullets: [
          "Khi khung add-in đang mở, add-in đọc các đoạn văn của văn bản để kiểm tra chính tả liên tục và gửi những đoạn mới hoặc vừa sửa tới máy chủ weRAG. Đóng khung add-in thì việc đọc dừng lại.",
          "Add-in chỉ thay đổi văn bản khi bạn bấm nút áp dụng hoặc đồng ý trong cuộc trò chuyện.",
          "Đăng nhập qua trình duyệt bằng mã thiết bị; add-in không thấy mật khẩu của bạn.",
        ],
      },
      {
        heading: "9. Thay đổi và liên hệ",
        paragraphs: [
          "Chúng tôi sẽ thông báo trên trang này khi chính sách thay đổi.",
          `Liên hệ: ${op.name}, ${op.address}, email ${op.email}.`,
        ],
      },
    ],
  },
  terms: {
    title: "Điều khoản sử dụng",
    intro: `Khi sử dụng weRAG (trang web, ứng dụng và add-in cho Microsoft Word) do ${op.name} cung cấp, bạn đồng ý với các điều khoản dưới đây.`,
    sections: [
      {
        heading: "1. Dịch vụ",
        paragraphs: [
          "weRAG là trợ lý tra cứu, hỏi đáp và soạn thảo văn bản dựa trên kho tri thức pháp luật và tài liệu của bạn.",
        ],
      },
      {
        heading: "2. Tài khoản",
        bullets: [
          "Bạn chịu trách nhiệm giữ bí mật thông tin đăng nhập và mọi hoạt động dưới tài khoản của mình.",
          "Để bảo vệ tài khoản, đăng nhập sai nhiều lần sẽ bị tạm khóa trong thời gian ngắn; bạn được thông báo khi mật khẩu đổi, 2FA tắt hoặc đăng nhập bị khóa.",
          "Quản trị viên tổ chức có thể quản lý thành viên và quyền truy cập trong tổ chức.",
        ],
      },
      {
        heading: "3. Nội dung của bạn",
        paragraphs: [
          "Bạn giữ toàn bộ quyền đối với tài liệu và nội dung bạn đưa vào weRAG. Bạn cho phép chúng tôi xử lý nội dung đó trong phạm vi cần thiết để cung cấp dịch vụ, như mô tả trong Chính sách quyền riêng tư.",
          "Bạn cam kết có quyền hợp pháp với nội dung tải lên và không tải lên nội dung vi phạm pháp luật.",
        ],
      },
      {
        heading: "4. Kết quả do AI tạo ra",
        paragraphs: [
          "Câu trả lời, đề xuất và kết quả kiểm tra do AI tạo ra chỉ mang tính tham khảo, có thể chưa đầy đủ hoặc chưa chính xác, và không thay thế ý kiến tư vấn pháp lý chuyên nghiệp. Hãy đối chiếu với văn bản gốc được trích dẫn trước khi sử dụng.",
        ],
      },
      {
        heading: "5. Sử dụng được phép",
        bullets: [
          "Không dùng dịch vụ cho mục đích vi phạm pháp luật.",
          "Không tìm cách truy cập trái phép, gây quá tải hoặc làm gián đoạn hệ thống.",
          "Không khai thác tự động hàng loạt dữ liệu ngoài các giao diện được cung cấp.",
        ],
      },
      {
        heading: "6. Gói cước và thanh toán",
        paragraphs: [
          "Một số tính năng cần gói cước trả phí. Giá, hạn mức và thời hạn của từng gói được công bố trên trang gói cước. Thanh toán bằng chuyển khoản ngân hàng; gói được kích hoạt sau khi khoản thanh toán được xác nhận. Add-in cho Word có thể yêu cầu mua thêm gói cước.",
        ],
      },
      {
        heading: "7. Tạm ngừng và chấm dứt",
        paragraphs: [
          "Chúng tôi có thể tạm khóa tài khoản vi phạm các điều khoản này. Bạn có thể ngừng sử dụng và tự xóa tài khoản trong mục Tài khoản bất cứ lúc nào (xem Chính sách quyền riêng tư về dữ liệu được giữ lại).",
        ],
      },
      {
        heading: "8. Giới hạn trách nhiệm",
        paragraphs: [
          "Dịch vụ được cung cấp theo hiện trạng. Trong phạm vi pháp luật cho phép, chúng tôi không chịu trách nhiệm về thiệt hại gián tiếp phát sinh từ việc sử dụng kết quả do AI tạo ra hoặc từ việc gián đoạn dịch vụ.",
        ],
      },
      {
        heading: "9. Luật áp dụng và liên hệ",
        paragraphs: [
          "Các điều khoản này được điều chỉnh bởi pháp luật Việt Nam. Chúng tôi sẽ thông báo trên trang này khi điều khoản thay đổi.",
          `Liên hệ: ${op.name}, ${op.address}, email ${op.email}.`,
        ],
      },
    ],
  },
  support: {
    title: "Hỗ trợ",
    intro: `Cần giúp đỡ với weRAG hoặc add-in cho Microsoft Word? Gửi email tới ${op.email}, nêu tài khoản đăng nhập và mô tả vấn đề; chúng tôi phản hồi trong giờ làm việc.`,
    sections: [
      {
        heading: "Cài add-in cho Word",
        bullets: [
          "Từ kho add-in: trong Word chọn Insert → Get Add-ins (hoặc Home → Add-ins), tìm \"weRAG\" và bấm Add.",
          "Cách khác (Windows, macOS, Word trên web): xem mục \"Cài đặt add-in Word\" trên trang đăng nhập.",
          "Yêu cầu: Word 2019 trở lên (Windows hoặc macOS), Microsoft 365, hoặc Word trên web.",
        ],
      },
      {
        heading: "Đăng nhập trong add-in",
        bullets: [
          "Mở add-in, bấm đăng nhập: add-in hiện một mã và mở trang đăng nhập trên trình duyệt.",
          "Đăng nhập bằng tài khoản weRAG, xác nhận mã; add-in tự đăng nhập.",
          "Chưa có tài khoản? Đăng ký trên trang web weRAG.",
        ],
      },
      {
        heading: "Câu hỏi thường gặp",
        bullets: [
          "Hết hạn mức: xem gói cước trong mục Cài đặt → Gói & thanh toán → Gói sử dụng, hoặc liên hệ quản trị viên tổ chức.",
          "Add-in không sửa văn bản của tôi? Đúng vậy: add-in chỉ đánh dấu và đề xuất, văn bản chỉ thay đổi khi bạn bấm áp dụng.",
          "Gỡ add-in: trong Word mở My Add-ins, chọn weRAG và bấm Remove.",
        ],
      },
    ],
  },
};

const en: Record<LegalPageKey, LegalDocument> = {
  privacy: {
    title: "Privacy policy",
    intro: `This policy explains how weRAG (the website, the app and the add-in for Microsoft Word) collects, uses and protects your data. weRAG is operated by ${op.name}.`,
    sections: [
      {
        heading: "1. Data we collect",
        bullets: [
          "Account information: user name, email, the organisation you belong to and your role in it.",
          "Content you provide: questions, messages, and files uploaded to a knowledge base or a conversation.",
          "Word document content: when you use the add-in, the text of the open document (or the passage you selected) is sent to the weRAG server to answer, check spelling or formatting, or suggest rewrites.",
          "Usage data: number of questions, tokens, processed pages and times of use — to meter plan quotas.",
          "Technical data: the IP address, browser and device of each sign-in session, sign-in and error logs — to run and secure the service (you can review and sign out sessions under Security).",
          "Payment information: order codes and bank-transfer references. We never receive or store card numbers.",
        ],
      },
      {
        heading: "2. How we use data",
        bullets: [
          "To provide the service: search, cited answers, document checks and drafting.",
          "To meter quotas, manage plans and confirm payments.",
          "For security, abuse detection and troubleshooting.",
          "To improve and train models: conversation content (your questions, the answers and the document passages used to answer them) and feedback you choose to give (for example \"Not an error\" or rating an answer) are used to improve and train weRAG's own models.",
        ],
      },
      {
        heading: "3. AI processing",
        paragraphs: [
          "On the weRAG service we provide, OCR, spell checking and some assistants run on servers we operate. The basic assistants (Reasoning, Advanced reasoning, Document drafting, Quick answers, Small-business tax advice) use DeepSeek's language model through its API: your question, recent conversation history, relevant memory notes, the text of the document you are drafting or attached files, and the relevant document passages are sent to DeepSeek's servers outside Vietnam to generate the answer. DeepSeek processes that content under its own API terms. Conversation content used for training (section 2) serves only weRAG's own models; we never sell or supply your document content for other parties to train their models (DeepSeek processes the content sent to it under DeepSeek's API terms, as stated above). Organisations that run weRAG on their own servers may configure other models; their own policy then applies.",
          "When web search is enabled, a short search query derived from your request (not your whole document) is sent to the configured search service.",
        ],
      },
      {
        heading: "4. Sharing",
        bullets: [
          "Within your organisation, according to the permissions its administrators set (for example shared knowledge bases).",
          "With infrastructure providers that help run the service (servers, storage), under confidentiality obligations.",
          "With the AI model provider DeepSeek, only the content needed to answer when you use the basic assistants (see section 3).",
          "When required by law or a lawful request from a competent authority.",
          "We do not sell personal data.",
        ],
      },
      {
        heading: "5. Storage and security",
        paragraphs: [
          "Data is stored on servers located in Vietnam (except the content sent to DeepSeek to generate answers, which is processed abroad — see section 3), sent over encrypted HTTPS connections, protected by organisation- and role-based access control, and backed up regularly.",
        ],
      },
      {
        heading: "6. Retention",
        paragraphs: [
          `Data is kept while your account is active. When you delete a conversation or document, it is no longer accessible through the service.`,
          "You can delete your account yourself under Account. Your conversations, attachments, memory, notifications and sign-in sessions are then removed for good, including the original files in storage; knowledge bases of an organisation that has only you are deleted too (except ones shared with another organisation or public — the deletion page tells you first). The account is anonymised, so the email can be registered again.",
          "Your conversation content is also removed from the training data store within a few days of the account being deleted; training sets extracted before then and older backups are not rewritten but expire on their own schedule. Raw technical logs of the system expire after 30 days.",
          "After an account is deleted we keep orders, invoices and audit logs (which may contain your email) for accounting and security obligations; documents you added to an organisation's knowledge base belong to that organisation. Older backups expire on the backup schedule.",
        ],
      },
      {
        heading: "7. Your rights",
        paragraphs: [
          `Under Vietnamese personal data protection law you may access, correct and delete your data, withdraw consent and lodge a complaint.`,
          "You can do this yourself under Account: download my data (a .zip with your profile, organisations, conversations, memory, notifications and orders), edit your profile, change your email (confirmed through the new address, with an undo link sent to the old one) and delete your account. Consent is withdrawn by deleting the account.",
          `Other requests or complaints: ${op.email}.`,
        ],
      },
      {
        heading: "8. The Microsoft Word add-in",
        bullets: [
          "While the add-in pane is open, it reads the document's paragraphs for continuous spell checking and sends new or edited paragraphs to the weRAG server. Closing the pane stops this.",
          "The add-in changes the document only when you click an apply button or agree in the conversation.",
          "Sign-in happens in your browser with a device code; the add-in never sees your password.",
        ],
      },
      {
        heading: "9. Changes and contact",
        paragraphs: [
          "We will announce changes to this policy on this page.",
          `Contact: ${op.name}, ${op.address}, email ${op.email}.`,
        ],
      },
    ],
  },
  terms: {
    title: "Terms of use",
    intro: `By using weRAG (the website, the app and the add-in for Microsoft Word), provided by ${op.name}, you agree to the terms below.`,
    sections: [
      {
        heading: "1. The service",
        paragraphs: [
          "weRAG is an assistant for looking up, asking about and drafting documents, grounded in a legal knowledge base and your own documents.",
        ],
      },
      {
        heading: "2. Accounts",
        bullets: [
          "You are responsible for keeping your sign-in details secret and for all activity under your account.",
          "To protect accounts, repeated failed sign-ins are locked for a short time; you are notified when your password changes, 2FA is turned off or sign-in is locked.",
          "Organisation administrators may manage members and access within their organisation.",
        ],
      },
      {
        heading: "3. Your content",
        paragraphs: [
          "You keep all rights to the documents and content you bring into weRAG. You allow us to process that content as needed to provide the service, as described in the Privacy policy.",
          "You confirm you have the right to upload your content and will not upload unlawful content.",
        ],
      },
      {
        heading: "4. AI-generated output",
        paragraphs: [
          "Answers, suggestions and check results generated by AI are for reference only, may be incomplete or inaccurate, and are not a substitute for professional legal advice. Check them against the cited source documents before relying on them.",
        ],
      },
      {
        heading: "5. Acceptable use",
        bullets: [
          "Do not use the service for unlawful purposes.",
          "Do not attempt unauthorised access, overload or disrupt the system.",
          "Do not bulk-harvest data outside the interfaces provided.",
        ],
      },
      {
        heading: "6. Plans and payment",
        paragraphs: [
          "Some features require a paid plan. Prices, quotas and durations are published on the pricing page. Payment is by bank transfer; a plan is activated once the payment is confirmed. The Word add-in may require an additional purchase.",
        ],
      },
      {
        heading: "7. Suspension and termination",
        paragraphs: [
          "We may suspend accounts that breach these terms. You may stop using the service and delete your account yourself under Account at any time (see the privacy policy for what is kept).",
        ],
      },
      {
        heading: "8. Limitation of liability",
        paragraphs: [
          "The service is provided as is. To the extent permitted by law, we are not liable for indirect damages arising from the use of AI-generated output or from service interruptions.",
        ],
      },
      {
        heading: "9. Governing law and contact",
        paragraphs: [
          "These terms are governed by the laws of Vietnam. We will announce changes on this page.",
          `Contact: ${op.name}, ${op.address}, email ${op.email}.`,
        ],
      },
    ],
  },
  support: {
    title: "Support",
    intro: `Need help with weRAG or the add-in for Microsoft Word? Email ${op.email} with your sign-in name and a description of the problem; we reply during business hours.`,
    sections: [
      {
        heading: "Install the Word add-in",
        bullets: [
          "From the add-in store: in Word choose Insert → Get Add-ins (or Home → Add-ins), search for \"weRAG\" and click Add.",
          "Other ways (Windows, macOS, Word on the web): see \"Install the Word add-in\" on the sign-in page.",
          "Requirements: Word 2019 or later (Windows or macOS), Microsoft 365, or Word on the web.",
        ],
      },
      {
        heading: "Signing in to the add-in",
        bullets: [
          "Open the add-in and click sign in: it shows a code and opens the sign-in page in your browser.",
          "Sign in with your weRAG account and confirm the code; the add-in signs in by itself.",
          "No account yet? Sign up on the weRAG website.",
        ],
      },
      {
        heading: "Frequently asked questions",
        bullets: [
          "Out of quota: see your plan under Settings → Plan & billing → Usage package, or contact your organisation administrator.",
          "The add-in does not edit my document? By design: it marks and suggests, and the document changes only when you click apply.",
          "Remove the add-in: in Word open My Add-ins, choose weRAG and click Remove.",
        ],
      },
    ],
  },
};

export function legalDocument(page: LegalPageKey, locale: Locale): LegalDocument {
  return (locale === "en" ? en : vi)[page];
}
